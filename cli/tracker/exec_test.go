package tracker_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Avanxo-Technology/hdf/cli/tracker"
	"github.com/Avanxo-Technology/hdf/cli/tracker/trackertest"
)

// adapter builds the test adapter once into dir as hdf-tracker-file.
func adapter(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	out := filepath.Join(dir, tracker.AdapterFile("file"))
	if b, err := exec.Command("go", "build", "-o", out, "./testdata/fileadapter").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, b)
	}
	return dir
}

func TestExecKeepsTheContract(t *testing.T) {
	dir := adapter(t)
	path, err := tracker.Lookup(dir, "file")
	if err != nil {
		t.Fatal(err)
	}
	st := filepath.Join(t.TempDir(), "state.json")
	b, _ := json.Marshal(map[string]any{"tasks": []tracker.Task{{ID: "7", Ticket: "ABC-1", Title: "A task", Status: "todo"}}})
	if err := os.WriteFile(st, b, 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"PATH": os.Getenv("PATH"), "HOME": "/home/x", "HDF_FAKE_TOKEN": "t0ken", "GH_TOKEN": "secret", "ANTHROPIC_API_KEY": "secret"}
	e := &tracker.Exec{Path: path, Config: tracker.Config{"state": st}, Getenv: func(k string) string { return env[k] }}
	trackertest.Contract(t, trackertest.Fixture{Tracker: e, Ticket: "ABC-1", MoveTo: "doing", Unknown: "ABC-9"})

	// The adapter gets its own token and nothing else secret.
	id, err := e.Whoami(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(id.Name, "HDF_FAKE_TOKEN") || strings.Contains(id.Name, "GH_TOKEN") || strings.Contains(id.Name, "ANTHROPIC") {
		t.Fatalf("environment of the adapter: %s", id.Name)
	}

	// No token: the call stops before the adapter runs.
	delete(env, "HDF_FAKE_TOKEN")
	if _, err := e.Tasks(context.Background()); err == nil || !strings.Contains(err.Error(), "HDF_FAKE_TOKEN") {
		t.Fatalf("without the token: %v", err)
	}
}

func TestLookup(t *testing.T) {
	if _, err := tracker.Lookup(t.TempDir(), "file"); err == nil || !strings.Contains(err.Error(), "make install") {
		t.Fatalf("missing adapter: %v", err)
	}
	if _, err := tracker.Lookup(t.TempDir(), "../x"); err == nil {
		t.Fatal("a name with a path must fail")
	}
}

func TestCanMove(t *testing.T) {
	d := tracker.Description{Transitions: map[string][]string{"done": {"todo"}}}
	if !d.CanMove("done", "todo") || d.CanMove("done", "blocked") || !d.CanMove("x", "x") {
		t.Fatal("transitions")
	}
	if !(tracker.Description{}).CanMove("a", "b") {
		t.Fatal("no transitions: any change")
	}
}
