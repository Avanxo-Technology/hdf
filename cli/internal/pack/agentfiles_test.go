package pack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func agentFiles(t *testing.T, dockerfile, compose string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, agentDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if dockerfile != "" {
		if err := os.WriteFile(filepath.Join(dir, agentDockerfile), []byte(dockerfile), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if compose != "" {
		if err := os.WriteFile(filepath.Join(dir, agentCompose), []byte(compose), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const baseDockerfile = "ARG HDF_AGENT_BASE\nFROM ${HDF_AGENT_BASE}\n"

func TestReadAgentSpec(t *testing.T) {
	spec, err := ReadAgentSpec(agentFiles(t, baseDockerfile, testAgentCompose))
	if err != nil {
		t.Fatal(err)
	}
	if !spec.HasCompose || strings.Join(spec.Services, ",") != "db" || spec.Port != 8080 || spec.Environment["DATABASE_URL"] == "" ||
		strings.Join(spec.Volumes, ",") != "cache:/home/agente/.cache/tool" || strings.Join(spec.DependsOn, ",") != "db" || strings.Join(spec.Prepare, " ") != "tool fetch" {
		t.Fatalf("spec %+v", spec)
	}
	// Without compose.yml: the agent alone.
	if spec, err := ReadAgentSpec(agentFiles(t, baseDockerfile, "")); err != nil || spec.HasCompose || spec.Port != 0 {
		t.Fatalf("no compose: %+v %v", spec, err)
	}
	// A multi-stage Dockerfile whose last stage is the base.
	if _, err := ReadAgentSpec(agentFiles(t, "ARG HDF_AGENT_BASE\nFROM golang:1.26 AS tools\nRUN go install x@latest\nfrom $HDF_AGENT_BASE\nCOPY --from=tools /go/bin/x /usr/local/bin/\n", "")); err != nil {
		t.Fatalf("multi-stage: %v", err)
	}
}

func TestReadAgentSpecRefuses(t *testing.T) {
	compose := func(s string) string { return s + "\nvolumes: { cache: {} }\n" }
	for _, c := range []struct{ name, dockerfile, compose, want string }{
		{"no Dockerfile", "", "", "hdf/agent/Dockerfile is missing"},
		{"another base image", "FROM ubuntu:24.04\n", "", "the last FROM must be ${HDF_AGENT_BASE}"},
		{"base, then another image", baseDockerfile + "FROM debian\n", "", "the last FROM must be ${HDF_AGENT_BASE}"},
		{"ARG after the first FROM", "FROM golang:1.26 AS tools\nARG HDF_AGENT_BASE\nFROM ${HDF_AGENT_BASE}\n", "", "put `ARG HDF_AGENT_BASE` before the first FROM"},
		{"no ARG", "FROM ${HDF_AGENT_BASE}\n", "", "put `ARG HDF_AGENT_BASE` before the first FROM"},
		{"the agent service", baseDockerfile, "services: { agent: { image: x } }\n", "the service agent is hdf's"},
		{"a variable hdf sets", baseDockerfile, "x-hdf-agent: { environment: { HDF_AGENT_ROLE: specialist } }\n", "HDF_AGENT_ROLE is set by hdf"},
		{"an Anthropic key", baseDockerfile, "x-hdf-agent: { environment: { ANTHROPIC_API_KEY: k } }\n", "ANTHROPIC_API_KEY is set by hdf"},
		{"a folder of this machine", baseDockerfile, compose("x-hdf-agent: { volumes: [\"/Users/me:/home/agente/x\"] }"), "not a folder of this machine"},
		{"a relative folder", baseDockerfile, compose("x-hdf-agent: { volumes: [\"./secrets:/home/agente/x\"] }"), "not a folder of this machine"},
		{"a path outside the home", baseDockerfile, compose("x-hdf-agent: { volumes: [\"cache:/usr/local/bin\"] }"), "must be in /home/agente"},
		{"a mode", baseDockerfile, compose("x-hdf-agent: { volumes: [\"cache:/home/agente/x:ro\"] }"), "without a mode"},
		{"a path that leaves the home", baseDockerfile, compose("x-hdf-agent: { volumes: [\"cache:/home/agente/../../etc\"] }"), "must be in /home/agente"},
		{"the Claude login", baseDockerfile, compose("x-hdf-agent: { volumes: [\"cache:/home/agente/.claude\"] }"), "not .claude"},
		{"the keys' service", baseDockerfile, "services: { hdf-keys: { image: x } }\n", "hdf-keys is hdf's"},
		{"the keys file", baseDockerfile, "services: { db: { image: x, env_file: ['${HDF_AGENT_ENV}'] } }\n", "without variables"},
		{"the keys file as a volume", baseDockerfile, "services: { db: { image: x, volumes: ['${HDF_AGENT_ENV}:/k:ro'] } }\n", "has a variable"},
		{"a folder of this machine", baseDockerfile, "services: { db: { image: x, volumes: ['/var/run/docker.sock:/s'] } }\n", "relative to hdf/agent"},
		{"a folder outside the project", baseDockerfile, "services: { db: { image: x, volumes: ['../../../x:/x'] } }\n", "leads out of the project"},
		{"a bind in the long form", baseDockerfile, "services: { db: { image: x, volumes: [{ type: bind, source: ~/.config, target: /x }] } }\n", "relative to hdf/agent"},
		{"the keys' network from a service", baseDockerfile, "services: { db: { image: x, networks: [hdf-keys] } }\n", "declare hdf-keys"},
		{"the keys' processes", baseDockerfile, "services: { db: { image: x, pid: 'service:hdf-keys' } }\n", "pid is not supported"},
		{"the keys' ports", baseDockerfile, "services: { db: { image: x, network_mode: 'service:hdf-keys' } }\n", "network_mode is not supported"},
		{"the keys' volumes", baseDockerfile, "services: { db: { image: x, volumes_from: [hdf-keys] } }\n", "volumes_from is not supported"},
		{"hdf's own service", baseDockerfile, "services: { db: { image: x, extends: { file: ../../.devcontainer/compose.yml, service: hdf-keys } } }\n", "extends is not supported"},
		{"a privileged service", baseDockerfile, "services: { db: { image: x, privileged: true } }\n", "privileged is not supported"},
		{"a second document", baseDockerfile, "services: { db: { image: x } }\n---\nservices: { db: { pid: 'service:hdf-keys' } }\n", "more than one YAML document"},
		{"a variable as a network", baseDockerfile, "services: { db: { image: x, networks: ['${N:-hdf-keys}'] } }\nnetworks: { '${N:-hdf-keys}': {} }\n", "networks"},
		{"the agent's volumes in a service", baseDockerfile, "services: { db: { image: x, volumes: ['hdf-keys-ca:/a'] } }\n", "declare hdf-keys-ca"},
		{"the same in the long form", baseDockerfile, "services: { db: { image: x, volumes: [{ type: volume, source: claude, target: /a }] } }\n", "declare claude"},
		{"a drive as a volume", baseDockerfile, "services: { db: { image: x, volumes: ['c:/etc:/a'] } }\nvolumes: { c: {} }\n", "volumes"},
		{"a Dockerfile of this machine", baseDockerfile, "services: { db: { build: { context: ., dockerfile: /etc/hosts } } }\n", "relative to the context"},
		{"a Dockerfile outside the project", baseDockerfile, "services: { db: { build: { context: ../.., dockerfile: ../x } } }\n", "leads out of the project"},
		{"a volume driver", baseDockerfile, "volumes: { v1: { driver: nfs } }\n", "driver nfs is not supported"},
		{"a file as a secret", baseDockerfile, "secrets: { k: { file: /x } }\n", "secrets is not supported"},
		{"a volume on a folder", baseDockerfile, "volumes: { v1: { driver_opts: { device: /x } } }\n", "driver_opts is not supported"},
		{"the keys' network", baseDockerfile, "networks: { hdf-keys: {} }\n", "the agent's own"},
		{"the keys' certificate", baseDockerfile, "volumes: { hdf-keys-ca: {} }\n", "the agent's own"},
		{"the agent's own volume", baseDockerfile, "volumes: { claude: {} }\nx-hdf-agent: { volumes: [\"claude:/home/agente/x\"] }\n", "the agent's own"},
		{"an undeclared volume", baseDockerfile, "x-hdf-agent: { volumes: [\"other:/home/agente/x\"] }\n", "declare the volume other"},
		{"an unknown service", baseDockerfile, "x-hdf-agent: { depends_on: [db] }\n", "db is not a service"},
		{"a port out of range", baseDockerfile, "x-hdf-agent: { port: 70000 }\n", "is not a port"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := ReadAgentSpec(agentFiles(t, c.dockerfile, c.compose))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err %v, want %q", err, c.want)
			}
		})
	}
}

func TestReadAgentSpecAcceptsCommonFiles(t *testing.T) {
	dir := agentFiles(t, baseDockerfile, `---
services:
  db:
    image: postgres:17
    volumes: ["data:/data", "./init:/init:ro", "/cache", { type: volume, source: data, target: /x }]
    networks: [back, default]
    env_file: [db.env]
  cms:
    build: { context: ../.., dockerfile: deploy/Dockerfile.cms }
volumes: { data: { driver: local } }
networks: { back: { driver: bridge } }
`)
	if _, err := ReadAgentSpec(dir); err != nil {
		t.Error(err)
	}
}
