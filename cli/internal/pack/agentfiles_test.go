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
		{"the agent's own volume", baseDockerfile, "volumes: { claude: {} }\nx-hdf-agent: { volumes: [\"claude:/home/agente/x\"] }\n", "the agent's own volume"},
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
