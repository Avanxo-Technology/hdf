package pack

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// The project's agent files, in hdf/agent/ of its repository. The HDF core's
// guard keeps the agent from changing them.
const (
	agentDir        = "hdf/agent"
	agentDockerfile = "hdf/agent/Dockerfile"
	agentCompose    = "hdf/agent/compose.yml"
	agentSeed       = "hdf/agent/seed"
)

// AgentSpec is what a project declares about its agent: the services it
// needs (hdf/agent/compose.yml) and, under x-hdf-agent, what the agent
// container needs from them.
type AgentSpec struct {
	// HasCompose says whether hdf/agent/compose.yml exists.
	HasCompose bool
	// Services are the project's services: the agent's firewall lets it
	// reach each by name.
	Services []string
	// Port is the app's port inside the agent container; 0 publishes none.
	Port int
	// Environment adds variables to the agent container.
	Environment map[string]string
	// Volumes are named volumes of the project for the agent, NAME:PATH.
	Volumes []string
	// DependsOn are services the agent starts after.
	DependsOn []string
	// Prepare runs once before the agent starts, in a one-off agent
	// container without the firewall (e.g. go mod download).
	Prepare []string
}

type rawAgentCompose struct {
	Services map[string]any `yaml:"services"`
	Include  any            `yaml:"include"`
	Volumes  map[string]any `yaml:"volumes"`
	Networks map[string]any `yaml:"networks"`
	Agent    struct {
		Port        int               `yaml:"port"`
		Environment map[string]string `yaml:"environment"`
		Volumes     []string          `yaml:"volumes"`
		DependsOn   []string          `yaml:"depends_on"`
		Prepare     []string          `yaml:"prepare"`
	} `yaml:"x-hdf-agent"`
}

var (
	volumeNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]+$`)
	serviceRE    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	envNameRE    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	fromBaseRE   = regexp.MustCompile(`(?i)^FROM\s+\$\{?HDF_AGENT_BASE\}?(\s|$)`)
)

// reservedEnv are prefixes of variables hdf sets in the agent container.
var reservedEnv = []string{"HDF_", "ANTHROPIC_", "CLAUDE_", "NODE_EXTRA_CA_CERTS"}

// keysService is the container with the agent's keys, and its network.
const keysService = "hdf-keys"

// reservedVolumes are the agent's own volumes.
var reservedVolumes = []string{claudeVolume, "hdf-keys-ca"}

// ReadAgentSpec reads and checks the project's agent files. A problem in
// them is an error: hdf must not start an agent from files it does not
// understand.
func ReadAgentSpec(dir string) (AgentSpec, error) {
	var spec AgentSpec
	if err := checkAgentDockerfile(dir); err != nil {
		return spec, err
	}
	b, err := os.ReadFile(filepath.Join(dir, agentCompose))
	if errors.Is(err, fs.ErrNotExist) {
		return spec, nil
	}
	if err != nil {
		return spec, err
	}
	spec.HasCompose = true
	// Compose merges every document of the file, and hdf would check only one.
	docs := yaml.NewDecoder(bytes.NewReader(b))
	for n := 0; ; n++ {
		var doc yaml.Node
		if err := docs.Decode(&doc); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return spec, fmt.Errorf("%s: %w", agentCompose, err)
		}
		if n > 0 {
			return spec, fmt.Errorf("%s: the file has more than one YAML document (---); use one", agentCompose)
		}
	}
	var raw rawAgentCompose
	if err := yaml.Unmarshal(b, &raw); err != nil {
		return spec, fmt.Errorf("%s: %w", agentCompose, err)
	}
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%s: %s", agentCompose, fmt.Sprintf(format, a...))
	}
	for name := range raw.Services {
		if name == "agent" || name == "prepare" || name == keysService {
			return spec, bad("the service %s is hdf's; declare what the agent needs under x-hdf-agent", name)
		}
		if !serviceRE.MatchString(name) {
			return spec, bad("service name %q: use lowercase letters, digits, dashes and underscores", name)
		}
		spec.Services = append(spec.Services, name)
	}
	sort.Strings(spec.Services)
	if raw.Include != nil {
		return spec, bad("include is not supported: hdf reads the services, volumes and networks from this file only")
	}
	var top map[string]any
	if err := yaml.Unmarshal(b, &top); err != nil {
		return spec, bad("%v", err)
	}
	if err := onlyFields("the file", top, composeFields); err != nil {
		return spec, bad("%v", err)
	}
	if err := checkServices(dir, raw.Services, raw.Networks, raw.Volumes); err != nil {
		return spec, bad("%v", err)
	}
	// Each environment has volumes and networks of its own, and hdf deletes
	// them at the end: one with a fixed name would be shared.
	for kind, set := range map[string]map[string]any{"volumes": raw.Volumes, "networks": raw.Networks} {
		for name, v := range set {
			if name == keysService || slices.Contains(reservedVolumes, name) && kind == "volumes" {
				return spec, bad("%s: %s is the agent's own name; use another one", kind, name)
			}
			if !volumeNameRE.MatchString(name) {
				return spec, bad("%s: %q: use two or more lowercase letters, digits, dots, dashes and underscores", kind, name)
			}
			m, _ := v.(map[string]any)
			for _, k := range []string{"name", "external"} {
				if _, ok := m[k]; ok {
					return spec, bad("%s: %s has %s: it would be shared between environments; leave it out", kind, name, k)
				}
			}
			allowed := volumeFields
			if kind == "networks" {
				allowed = networkFields
			}
			if d, ok := m["driver"]; ok && d != map[string]any{"volumes": "local", "networks": "bridge"}[kind] {
				return spec, bad("%s: %s: driver %v is not supported", kind, name, d)
			}
			if err := onlyFields(kind+": "+name, m, allowed); err != nil {
				return spec, bad("%v", err)
			}
		}
	}
	a := raw.Agent
	if a.Port < 0 || a.Port > 65535 {
		return spec, bad("x-hdf-agent.port %d is not a port", a.Port)
	}
	spec.Port = a.Port
	spec.Environment = map[string]string{}
	for k, v := range a.Environment {
		if !envNameRE.MatchString(k) {
			return spec, bad("x-hdf-agent.environment: %q is not a variable name", k)
		}
		for _, p := range reservedEnv {
			if strings.HasPrefix(k, p) {
				return spec, bad("x-hdf-agent.environment: %s is set by hdf (variables starting with %s)", k, p)
			}
		}
		spec.Environment[k] = v
	}
	for _, v := range a.Volumes {
		name, path, ok := strings.Cut(v, ":")
		if !ok || !volumeNameRE.MatchString(name) {
			return spec, bad("x-hdf-agent.volumes: %q must be NAME:PATH with a named volume, not a folder of this machine", v)
		}
		if slices.Contains(reservedVolumes, name) {
			return spec, bad("x-hdf-agent.volumes: %s is the agent's own volume", name)
		}
		if _, declared := raw.Volumes[name]; !declared {
			return spec, bad("x-hdf-agent.volumes: declare the volume %s under volumes:", name)
		}
		if strings.Contains(path, ":") {
			return spec, bad("x-hdf-agent.volumes: %q: NAME:PATH only, without a mode", v)
		}
		if clean := filepath.Clean(path); !strings.HasPrefix(clean, "/home/agente/") || clean != path || strings.HasPrefix(clean, "/home/agente/.claude") {
			return spec, bad("x-hdf-agent.volumes: %q: the path must be in /home/agente (not .claude)", v)
		}
		spec.Volumes = append(spec.Volumes, v)
	}
	for _, s := range a.DependsOn {
		if !slices.Contains(spec.Services, s) {
			return spec, bad("x-hdf-agent.depends_on: %s is not a service of this file", s)
		}
	}
	spec.DependsOn = a.DependsOn
	spec.Prepare = a.Prepare
	return spec, nil
}

// checkAgentDockerfile checks that hdf/agent/Dockerfile builds on hdf's base
// image: its last FROM (the image the agent runs) is ${HDF_AGENT_BASE}, and
// `ARG HDF_AGENT_BASE` comes before the first FROM. An ARG after a FROM
// belongs to that stage only, so a later FROM reads it empty and the build
// fails with "base name should not be blank". Earlier stages may build tools
// from any image.
func checkAgentDockerfile(dir string) error {
	f, err := os.Open(filepath.Join(dir, agentDockerfile))
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s is missing: the project writes it (FROM ${HDF_AGENT_BASE}, then its tools); see docs/agent-files.md", agentDockerfile)
	}
	if err != nil {
		return err
	}
	defer f.Close()
	last := ""
	froms, globalArg := 0, false
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		switch {
		case strings.EqualFold(f[0], "FROM"):
			froms++
			last = line
		case strings.EqualFold(f[0], "ARG") && froms == 0 && len(f) > 1 && argName(f[1]) == "HDF_AGENT_BASE":
			globalArg = true
		}
	}
	if err := s.Err(); err != nil {
		return err
	}
	switch {
	case last == "":
		return fmt.Errorf("%s has no FROM ${HDF_AGENT_BASE}", agentDockerfile)
	case !fromBaseRE.MatchString(last):
		return fmt.Errorf("%s: the last FROM must be ${HDF_AGENT_BASE} (hdf's base image with the firewall), not %q", agentDockerfile, last)
	case !globalArg:
		return fmt.Errorf("%s: put `ARG HDF_AGENT_BASE` before the first FROM; an ARG after a FROM belongs to that stage, and the build fails with \"base name should not be blank\" (docs/agent-files.md)", agentDockerfile)
	}
	return nil
}

// argName is the name in an ARG instruction: NAME or NAME=default.
func argName(s string) string {
	n, _, _ := strings.Cut(s, "=")
	return n
}
