package pack

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The project's services run on the developer's machine, next to the
// container with the agent's keys. What hdf/agent/compose.yml may say is a
// closed list: a field that is not here could reach the keys, the engine or
// this machine's files.

var (
	composeFields = []string{"services", "volumes", "networks", "version"}
	serviceFields = []string{"image", "build", "command", "entrypoint", "environment", "env_file", "volumes", "networks",
		"ports", "expose", "depends_on", "healthcheck", "restart", "user", "working_dir", "tmpfs", "shm_size", "ulimits",
		"init", "platform", "labels", "logging", "stop_grace_period", "stop_signal", "mem_limit", "mem_reservation", "memswap_limit",
		"cpus", "pids_limit", "read_only", "cap_drop", "hostname", "pull_policy", "tty", "stdin_open"}
	buildFields   = []string{"context", "dockerfile", "dockerfile_inline", "args", "target", "labels", "shm_size", "platforms", "pull", "no_cache"}
	volumeFields  = []string{"labels", "driver"}
	networkFields = []string{"labels", "driver", "internal", "ipam", "enable_ipv6"}
	remoteRE      = regexp.MustCompile(`^(https?|git|ssh)://|^git@`)
)

func onlyFields(what string, m map[string]any, allowed []string) error {
	for k := range m {
		if !slices.Contains(allowed, k) && !strings.HasPrefix(k, "x-") {
			return fmt.Errorf("%s: %s is not supported (docs/agent-files.md lists the fields)", what, k)
		}
	}
	return nil
}

// checkServices checks the services of hdf/agent/compose.yml in the checkout
// dir, whose declared networks and volumes are given.
func checkServices(dir string, services, networks, volumes map[string]any) error {
	for name, v := range services {
		m, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("service %s is not a map", name)
		}
		if err := onlyFields("service "+name, m, serviceFields); err != nil {
			return err
		}
		bad := func(field string, err error) error { return fmt.Errorf("service %s: %s: %w", name, field, err) }
		switch b := m["build"].(type) {
		case string:
			if err := inCheckout(dir, b); err != nil {
				return bad("build", err)
			}
		case map[string]any:
			if err := onlyFields("service "+name+": build", b, buildFields); err != nil {
				return err
			}
			if err := inCheckout(dir, fmt.Sprint(b["context"])); err != nil {
				return bad("build", err)
			}
			if f, ok := b["dockerfile"]; ok {
				path := fmt.Sprint(f)
				if filepath.IsAbs(path) || remoteRE.MatchString(path) {
					return bad("build", fmt.Errorf("dockerfile %q: use a path relative to the context", path))
				}
				if err := inCheckout(dir, fmt.Sprint(b["context"])+"/"+path); err != nil {
					return bad("build", err)
				}
			}
		}
		for _, f := range list(m["env_file"]) {
			path, _ := f.(string)
			if e, ok := f.(map[string]any); ok {
				path = fmt.Sprint(e["path"])
			}
			if remoteRE.MatchString(path) {
				return bad("env_file", fmt.Errorf("%q is not a file of the project", path))
			}
			if err := inCheckout(dir, path); err != nil {
				return bad("env_file", err)
			}
		}
		for _, f := range list(m["volumes"]) {
			src := ""
			switch e := f.(type) {
			case string:
				before, _, two := strings.Cut(e, ":")
				if strings.Contains(e, "$") {
					return bad("volumes", fmt.Errorf("%q has a variable", e))
				}
				if !two {
					continue // unnamed
				}
				if !strings.ContainsAny(before, "/~\\") && before != "." && before != ".." {
					if _, ok := volumes[before]; !ok {
						return bad("volumes", fmt.Errorf("declare %s under volumes:", before))
					}
					continue
				}
				src = before
			case map[string]any:
				if t := fmt.Sprint(e["type"]); t == "volume" || t == "tmpfs" {
					if s, ok := e["source"]; ok {
						if _, declared := volumes[fmt.Sprint(s)]; !declared {
							return bad("volumes", fmt.Errorf("declare %v under volumes:", s))
						}
					}
					continue
				} else if t != "bind" {
					return bad("volumes", fmt.Errorf("type %s is not supported", t))
				}
				src = fmt.Sprint(e["source"])
			}
			if remoteRE.MatchString(src) {
				return bad("volumes", fmt.Errorf("%q is not a folder of the project", src))
			}
			if err := inCheckout(dir, src); err != nil {
				return bad("volumes", err)
			}
		}
		var nets []string
		if t, ok := m["networks"].(map[string]any); ok {
			for n := range t {
				nets = append(nets, n)
			}
		} else {
			for _, n := range list(m["networks"]) {
				nets = append(nets, fmt.Sprint(n))
			}
		}
		for _, n := range nets {
			if _, ok := networks[n]; !ok && n != "default" {
				return bad("networks", fmt.Errorf("declare %s under networks:", n))
			}
		}
	}
	return nil
}

// list is a value that compose takes alone or in a list.
func list(v any) []any {
	switch t := v.(type) {
	case nil:
		return nil
	case []any:
		return t
	}
	return []any{v}
}

// inCheckout checks that path, as hdf/agent/compose.yml gives it, stays in
// the project's checkout, also through links.
func inCheckout(dir, path string) error {
	if remoteRE.MatchString(path) {
		return nil
	}
	if path == "" || strings.ContainsAny(path, "$~") || filepath.IsAbs(path) {
		return fmt.Errorf("%q: use a path relative to hdf/agent, without variables", path)
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	full := filepath.Join(root, "hdf", "agent", path)
	// What does not exist yet has no link: check the part that does.
	for p := full; ; p = filepath.Dir(p) {
		real, err := filepath.EvalSymlinks(p)
		if err != nil && p != filepath.Dir(p) {
			continue
		}
		rel, rerr := filepath.Rel(root, filepath.Join(real, strings.TrimPrefix(full, p)))
		if err != nil || rerr != nil || rel == ".." || strings.HasPrefix(rel, "../") {
			return fmt.Errorf("%q leads out of the project", path)
		}
		return nil
	}
}
