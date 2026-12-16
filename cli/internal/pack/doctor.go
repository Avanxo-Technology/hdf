package pack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
	"github.com/Avanxo-Technology/hdf/cli/internal/org"
	"github.com/Avanxo-Technology/hdf/cli/tracker"
)

// lookPath finds a command in PATH. Tests replace it.
var lookPath = exec.LookPath

// DoctorFailed says how many checks of hdf doctor failed.
type DoctorFailed struct{ N int }

func (e *DoctorFailed) Error() string {
	return fmt.Sprintf("%d to fix (see above); docs/troubleshooting.md in the hdf repository explains each message", e.N)
}

// Doctor checks this machine for HDF (tools, the files make install puts in
// config.Dir(), the plugins in Claude Code), then the project in dir when it
// has HDF profiles. It prints one line per check and returns *DoctorFailed
// when any check fails.
func (g *Project) Doctor(ctx context.Context, dir string) error {
	failed := 0
	line := func(ok bool, what, fix string) {
		if ok {
			g.say("  ok    %s", what)
			return
		}
		failed++
		g.say("  FIX   %s\n        %s", what, fix)
	}
	cfg := config.Dir()
	install := "run make install in the cli folder of the hdf repository"

	g.say("machine")
	bin := filepath.Join(cfg, "bin")
	p, err := lookPath("hdf")
	line(err == nil && filepath.Dir(p) == bin, "hdf in PATH is "+filepath.Join(bin, "hdf"),
		`add it to PATH in your shell file: export PATH="`+bin+`:$PATH"`)
	_, err = lookPath("claude")
	line(err == nil, "Claude Code (claude) in PATH", "install Claude Code")

	arch := ""
	e := g.Engine.Or()
	if g.EngineErr != nil {
		line(false, "a container engine", g.EngineErr.Error())
		err = g.EngineErr
	} else {
		_, err = g.R.Run(ctx, nil, e.Bin, "info", "-f", e.VersionFormat)
		what := e.Label + " is running"
		if err == nil {
			if p := e.Product(func(a ...string) (string, error) { return g.R.Run(ctx, nil, e.Bin, a...) }); p != "" {
				what += ": " + p
			}
		}
		if g.EngineFrom != "" {
			what += " (" + string(g.EngineFrom) + "; hdf engine use changes it)"
		}
		line(err == nil, what, e.Start)
		if err == nil && e.Bin != "docker" {
			g.say("  note  VS Code dev containers need dev.containers.dockerPath set to %s", e.Bin)
		}
	}
	if err == nil {
		_, a, err := g.linuxBinary(ctx)
		line(err == nil, "hdf for the agent container's Linux ("+a+")", install)
		arch = a
	}

	staged, err := os.ReadDir(filepath.Join(cfg, "plugins"))
	var plugins []string
	for _, e := range staged {
		if _, err := os.Stat(filepath.Join(cfg, "plugins", e.Name(), ".claude-plugin", "plugin.json")); e.IsDir() && err == nil {
			plugins = append(plugins, e.Name())
		}
	}
	line(err == nil && len(plugins) > 0, "plugins for the agent container "+listed(plugins), install)

	orgs, _ := (&org.Orgs{Dir: cfg}).Names()
	line(len(orgs) > 0, "your organization's pack "+listed(orgs),
		"add it: hdf org add <git URL of your organization's pack> (docs/new-machine.md, step 3)")

	adapters := adapterNames(config.AdaptersDir())
	line(len(adapters) > 0, "tracker adapters for this machine "+listed(adapters), install)
	if arch != "" {
		linux := adapterNames(filepath.Join(cfg, "adapters", "linux-"+arch))
		line(len(linux) > 0, "tracker adapters for the agent container (linux-"+arch+")", install)
	}

	if len(plugins) > 0 {
		missing, err := g.notInClaude(ctx, plugins)
		line(err == nil && len(missing) == 0, "plugins installed in Claude Code",
			"install them in Claude Code: "+strings.Join(missing, ", ")+" (docs/new-machine.md, step 5)")
		on := enabledIn(claudeUserSettings(), plugins)
		line(len(on) == 0, "HDF plugins off for projects without HDF (not enabled at user scope)",
			"they are enabled for every project, so the HDF guard blocks merges and pushes in projects without HDF: "+
				"claude plugin disable "+strings.Join(on, " ")+" --scope user (each HDF project enables them in its .claude/settings.json)")
	}

	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(abs, "hdf", "profile.yml")); err == nil {
		g.say("project %s", abs)
		setup, err := config.LoadSetup(abs)
		line(err == nil, "profiles (hdf/org-profile.yml, hdf/profile.yml)", fmt.Sprint(err))
		if err == nil {
			d, derr := describeTracker(setup)
			line(derr == nil, "tracker adapter "+setup.Tracker, fmt.Sprint(derr))
			if derr == nil {
				line(os.Getenv(d.TokenEnv) != "", "your own "+d.Name+" token in this shell ("+d.TokenEnv+")",
					"export it from your shell file, from a secret store (docs/new-machine.md, step 4); hdf task on this machine writes as you")
			}
		}
		if len(plugins) > 0 {
			var off []string
			on := append(enabledIn(filepath.Join(abs, ".claude", "settings.json"), plugins),
				enabledIn(filepath.Join(abs, ".claude", "settings.local.json"), plugins)...)
			for _, p := range plugins {
				if !slices.ContainsFunc(on, func(id string) bool { n, _, _ := strings.Cut(id, "@"); return n == p }) {
					off = append(off, p)
				}
			}
			line(len(off) == 0, "HDF plugins enabled for this project (.claude/settings.json)",
				"not enabled here: "+strings.Join(off, ", ")+". From the project folder: claude plugin install <organization plugin>@<marketplace> --scope project (it enables its dependencies), or run the organization's bootstrap skill")
		}
		if _, err := os.Stat(filepath.Join(abs, ".devcontainer", ".env")); err != nil {
			line(false, "the agent's environment on this machine", "run hdf project init (docs/new-project.md or docs/existing-project.md)")
		} else {
			err := Check(abs)
			var nr *NotReady
			switch {
			case errors.As(err, &nr):
				for _, p := range nr.Problems {
					line(false, "agent", p)
				}
			case err != nil:
				return err
			default:
				line(true, "the agent can start (hdf project check)", "")
			}
		}
	}
	if failed > 0 {
		return &DoctorFailed{failed}
	}
	g.say("All good.")
	return nil
}

// claudeUserSettings is Claude Code's user settings file.
var claudeUserSettings = func() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "settings.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", "settings.json")
}

// enabledIn returns the ids (name@marketplace) of plugins that the settings
// file at path enables. A missing or unreadable file enables none.
func enabledIn(path string, plugins []string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var s struct {
		EnabledPlugins map[string]bool `json:"enabledPlugins"`
	}
	if json.Unmarshal(b, &s) != nil {
		return nil
	}
	var ids []string
	for id, on := range s.EnabledPlugins {
		name, _, _ := strings.Cut(id, "@")
		if on && slices.Contains(plugins, name) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// notInClaude returns the plugins that Claude Code has not installed, in any
// scope (claude plugin list --json: one object per install, id
// name@marketplace). Whether they are on is per project: see enabledIn.
func (g *Project) notInClaude(ctx context.Context, plugins []string) ([]string, error) {
	out, err := g.R.Run(ctx, nil, "claude", "plugin", "list", "--json")
	if err != nil {
		return plugins, err
	}
	type install struct {
		ID string `json:"id"`
	}
	var installs []install
	if err := json.Unmarshal([]byte(out), &installs); err != nil {
		return plugins, fmt.Errorf("claude plugin list --json: %w", err)
	}
	var missing []string
	for _, p := range plugins {
		if !slices.ContainsFunc(installs, func(i install) bool {
			name, _, _ := strings.Cut(i.ID, "@")
			return name == p
		}) {
			missing = append(missing, p)
		}
	}
	return missing, nil
}

// adapterNames lists the tracker adapters in dir.
func adapterNames(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		n, ok := strings.CutPrefix(e.Name(), tracker.AdapterFile(""))
		if ok && n != "" && !e.IsDir() {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names
}

func listed(names []string) string {
	if len(names) == 0 {
		return "(none)"
	}
	return "(" + strings.Join(names, ", ") + ")"
}
