package engine

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// withEngines replaces the table with docker and a second engine.
func withEngines(t *testing.T) {
	t.Helper()
	saved, savedOrder := engines, order
	engines = map[string]Engine{"docker": saved["docker"], "other": {Name: "other", Label: "Other", Bin: "other",
		Compose: []string{"compose"}, VersionFormat: "v", ArchFormat: "a", ProductFormat: "p", Products: "Other", Start: "start Other"}}
	order = []string{"docker", "other"}
	t.Cleanup(func() { engines, order = saved, savedOrder })
}

func machine(t *testing.T, inPath ...string) Machine {
	t.Helper()
	t.Setenv("HDF_ENGINE", "")
	return Machine{File: filepath.Join(t.TempDir(), "hdf", "engine"), LookPath: func(n string) (string, error) {
		for _, p := range inPath {
			if p == n {
				return "/usr/bin/" + n, nil
			}
		}
		return "", errors.New("not found")
	}}
}

func TestResolveOrder(t *testing.T) {
	withEngines(t)

	// None in PATH: says what to install.
	m := machine(t)
	if _, _, err := m.Resolve(); err == nil || !strings.Contains(err.Error(), "no container engine in PATH") || !strings.Contains(err.Error(), "OrbStack") {
		t.Fatalf("none: %v", err)
	}

	// One: detected and recorded.
	m = machine(t, "docker")
	if e, src, err := m.Resolve(); err != nil || e.Name != "docker" || src != FromDetected || m.Recorded() != "docker" {
		t.Fatalf("one: %v %v %v %q", e.Name, src, err, m.Recorded())
	}
	if _, src, _ := m.Resolve(); src != FromRecorded {
		t.Fatalf("second run: %v", src)
	}

	// Several, no terminal: stops; with an answer: records it.
	m = machine(t, "docker", "other")
	if _, _, err := m.Resolve(); err == nil || !strings.Contains(err.Error(), "several container engines in PATH (docker, other)") {
		t.Fatalf("several: %v", err)
	}
	m.Ask = func(names []string) (string, error) { return names[1], nil }
	if e, src, err := m.Resolve(); err != nil || e.Name != "other" || src != FromChosen || m.Recorded() != "other" {
		t.Fatalf("chosen: %v %v %v", e.Name, src, err)
	}

	// HDF_ENGINE wins over the record, for one shell.
	t.Setenv("HDF_ENGINE", "docker")
	if e, src, err := m.Resolve(); err != nil || e.Name != "docker" || src != FromEnv || m.Recorded() != "other" {
		t.Fatalf("env: %v %v %v", e.Name, src, err)
	}
	t.Setenv("HDF_ENGINE", "rkt")
	if _, _, err := m.Resolve(); err == nil || !strings.Contains(err.Error(), "hdf supports docker, other") {
		t.Fatalf("unknown env: %v", err)
	}
}

func TestRecordedEngineGone(t *testing.T) {
	withEngines(t)
	m := machine(t, "docker")
	if err := os.MkdirAll(filepath.Dir(m.File), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.File, []byte("other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Resolve(); err == nil || !strings.Contains(err.Error(), "this machine uses Other") || !strings.Contains(err.Error(), "hdf engine use") {
		t.Fatalf("gone: %v", err)
	}
	if err := os.WriteFile(m.File, []byte("rkt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Resolve(); err == nil || !strings.Contains(err.Error(), `"rkt"`) {
		t.Fatalf("unknown recorded: %v", err)
	}
}

func TestUse(t *testing.T) {
	withEngines(t)
	m := machine(t, "docker")
	if _, err := m.Use("other"); err == nil || !strings.Contains(err.Error(), "other is not in PATH") {
		t.Fatalf("not installed: %v", err)
	}
	if _, err := m.Use("rkt"); err == nil {
		t.Fatal("unknown engine")
	}
	if e, err := m.Use("docker"); err != nil || e.Name != "docker" || m.Recorded() != "docker" {
		t.Fatalf("use: %v %v", e, err)
	}
}

func TestEngines(t *testing.T) {
	if len(order) != len(engines) {
		t.Fatal("every engine is in order")
	}
	for _, name := range order {
		e := engines[name]
		if e.Name != name || e.Label == "" || e.Bin == "" || len(e.Compose) == 0 || e.VersionFormat == "" || e.ArchFormat == "" || e.ProductFormat == "" || e.Products == "" || e.Start == "" {
			t.Fatalf("engine %s: every field is needed: %+v", name, e)
		}
	}
	if got := (Engine{}).Or(); got.Bin != "docker" {
		t.Fatalf("zero value: %+v", got)
	}
	if got := Default.ComposeArgs("-f", "x.yml", "up"); !reflect.DeepEqual(got, []string{"compose", "-f", "x.yml", "up"}) {
		t.Fatalf("compose: %q", got)
	}
}
