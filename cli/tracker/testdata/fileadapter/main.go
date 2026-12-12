// Command fileadapter is a tracker adapter for the tests of tracker.Exec: an
// in-memory tracker kept in the JSON file named by config "state" between
// calls. Its whoami names the environment variables it got.
package main

import (
	"context"
	"encoding/json"
	"os"
	"sort"
	"strings"

	"github.com/Avanxo-Technology/hdf/cli/tracker"
	"github.com/Avanxo-Technology/hdf/cli/tracker/trackertest"
)

type state struct {
	Tasks []tracker.Task `json:"tasks"`
	Notes []tracker.Note `json:"notes"`
}

type fileTracker struct {
	*trackertest.Fake
	path string
}

func (f fileTracker) save() error {
	b, _ := json.Marshal(state{Tasks: f.Items, Notes: f.Log})
	return os.WriteFile(f.path, b, 0o600)
}

func (f fileTracker) Whoami(ctx context.Context) (tracker.Identity, error) {
	id, err := f.Fake.Whoami(ctx)
	var names []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		names = append(names, k)
	}
	sort.Strings(names)
	id.Name = strings.Join(names, ",")
	return id, err
}

func (f fileTracker) AddNote(ctx context.Context, t tracker.Task, body string) error {
	if err := f.Fake.AddNote(ctx, t, body); err != nil {
		return err
	}
	return f.save()
}

func (f fileTracker) SetStatus(ctx context.Context, t tracker.Task, status, reason string) error {
	if err := f.Fake.SetStatus(ctx, t, status, reason); err != nil {
		return err
	}
	return f.save()
}

func main() {
	os.Exit(tracker.Serve(context.Background(), os.Stdin, os.Stdout, func(c tracker.Config) (tracker.Tracker, error) {
		var st state
		if b, err := os.ReadFile(c["state"]); err == nil {
			_ = json.Unmarshal(b, &st)
		}
		f := trackertest.NewFake(st.Tasks...)
		f.Log = st.Notes
		return fileTracker{Fake: f, path: c["state"]}, nil
	}))
}
