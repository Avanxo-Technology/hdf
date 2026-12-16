package pack

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
)

const both = `[{"id":"hdf@hdf-claude","enabled":true,"scope":"user"},{"id":"hdf-tools@hdf-claude","enabled":true,"scope":"user"}]`

func TestDoctor(t *testing.T) {
	g, r, out := setup(t)
	ctx := context.Background()
	saved := lookPath
	lookPath = func(name string) (string, error) { return filepath.Join(config.Dir(), "bin", name), nil }
	t.Cleanup(func() { lookPath = saved })
	t.Setenv("HDF_ADAPTERS_DIR", filepath.Join(config.Dir(), "adapters", "linux-arm64"))
	r.plugins = both
	userSettings := filepath.Join(t.TempDir(), "settings.json")
	savedSettings := claudeUserSettings
	claudeUserSettings = func() string { return userSettings }
	t.Cleanup(func() { claudeUserSettings = savedSettings })

	// A machine without an organization pack.
	if err := g.Doctor(ctx, t.TempDir()); err == nil || !strings.Contains(out.String(), "hdf org add") {
		t.Fatalf("doctor: %v\n%s", err, out)
	}
	out.Reset()
	if err := os.MkdirAll(filepath.Join(config.Dir(), "orgs", "acme"), 0o700); err != nil {
		t.Fatal(err)
	}

	// A machine with everything, outside a project.
	if err := g.Doctor(ctx, t.TempDir()); err != nil {
		t.Fatalf("doctor: %v\n%s", err, out)
	}
	if !strings.Contains(out.String(), "tracker adapters for this machine (fake)") || !strings.Contains(out.String(), "All good.") {
		t.Fatalf("output:\n%s", out)
	}

	// Docker off and a plugin not installed in Claude Code.
	out.Reset()
	r.dockerErr, r.plugins = errors.New("docker info: cannot connect"), `[{"id":"hdf@hdf-claude","enabled":true}]`
	var df *DoctorFailed
	if err := g.Doctor(ctx, t.TempDir()); !errors.As(err, &df) || df.N != 2 || !strings.Contains(out.String(), "install them in Claude Code: hdf-tools") {
		t.Fatalf("doctor: %v\n%s", err, out)
	}

	// Installed but off here is fine; on at user scope runs HDF everywhere.
	out.Reset()
	r.dockerErr, r.plugins = nil, `[{"id":"hdf@hdf-claude","enabled":false,"scope":"project"},{"id":"hdf-tools@hdf-claude","enabled":false,"scope":"user"}]`
	if err := os.WriteFile(userSettings, []byte(`{"enabledPlugins":{"hdf@hdf-claude":true,"hdf-tools@hdf-claude":false,"other@x":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := g.Doctor(ctx, t.TempDir()); !errors.As(err, &df) || df.N != 1 || !strings.Contains(out.String(), "claude plugin disable hdf@hdf-claude --scope user") {
		t.Fatalf("doctor: %v\n%s", err, out)
	}
	if err := os.WriteFile(userSettings, []byte(`{"enabledPlugins":{"other@x":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// A project not set up on this machine, without the person's token.
	out.Reset()
	r.dockerErr, r.plugins = nil, both
	t.Setenv(keyTracker, "")
	dir := profiledProject(t, orgProfile, projectProfile)
	if err := g.Doctor(ctx, dir); !errors.As(err, &df) || df.N != 3 {
		t.Fatalf("doctor: %v\n%s", err, out)
	}
	for _, want := range []string{"your own Fake token in this shell (HDF_FAKE_TOKEN)", "run hdf project init", "not enabled here: hdf, hdf-tools"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".devcontainer")); err == nil {
		t.Fatal("doctor must not change the project")
	}

	// The project enables the HDF plugins: one in settings.json, one in
	// settings.local.json.
	out.Reset()
	for f, body := range map[string]string{
		"settings.json":       `{"enabledPlugins":{"hdf@hdf-claude":true}}`,
		"settings.local.json": `{"enabledPlugins":{"hdf-tools@hdf-claude":true}}`,
	} {
		if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".claude", f), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.Doctor(ctx, dir); !errors.As(err, &df) || df.N != 2 || !strings.Contains(out.String(), "ok    HDF plugins enabled for this project") {
		t.Fatalf("doctor: %v\n%s", err, out)
	}
}
