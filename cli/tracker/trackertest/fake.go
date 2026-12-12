// Package trackertest helps test the tracker contract: an in-memory Tracker
// for the CLI's own tests, and Contract, which every adapter must pass.
package trackertest

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Avanxo-Technology/hdf/cli/tracker"
)

// Fake is an in-memory Tracker. Notes it writes carry Me as author.
type Fake struct {
	Desc tracker.Description
	Me   tracker.Identity
	Now  func() time.Time
	// Err, when set, is returned by every call (a tracker that is down).
	Err error

	mu    sync.Mutex
	Items []tracker.Task
	Log   []tracker.Note
	Calls []string
}

// NewFake returns a Fake with one person as the token's owner.
func NewFake(tasks ...tracker.Task) *Fake {
	return &Fake{
		Desc:  tracker.Description{Name: "Fake", TokenEnv: "HDF_FAKE_TOKEN", TokenHelp: "any value", Hosts: []string{"tracker.example.test"}},
		Me:    tracker.Identity{ID: "1", Kind: tracker.Human, Name: "a person"},
		Now:   time.Now,
		Items: tasks,
	}
}

func (f *Fake) called(op string) error {
	f.Calls = append(f.Calls, op)
	return f.Err
}

// Describe implements tracker.Tracker.
func (f *Fake) Describe(context.Context) (tracker.Description, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Desc, f.called(tracker.OpDescribe)
}

// Whoami implements tracker.Tracker.
func (f *Fake) Whoami(context.Context) (tracker.Identity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Me, f.called(tracker.OpWhoami)
}

// Tasks implements tracker.Tracker.
func (f *Fake) Tasks(context.Context) ([]tracker.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.Items), f.called(tracker.OpTasks)
}

// Find implements tracker.Tracker.
func (f *Fake) Find(_ context.Context, ref string) (tracker.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.called(tracker.OpFind); err != nil {
		return tracker.Task{}, err
	}
	for _, t := range f.Items {
		if t.Ticket == ref || t.ID == ref {
			return t, nil
		}
	}
	return tracker.Task{}, fmt.Errorf("task %s not found", ref)
}

// Notes implements tracker.Tracker.
func (f *Fake) Notes(_ context.Context, tasks []tracker.Task) ([]tracker.Note, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.called(tracker.OpNotes); err != nil {
		return nil, err
	}
	var out []tracker.Note
	for _, n := range f.Log {
		for _, t := range tasks {
			if n.TaskID == t.ID {
				out = append(out, n)
			}
		}
	}
	return out, nil
}

// AddNote implements tracker.Tracker.
func (f *Fake) AddNote(_ context.Context, task tracker.Task, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.called(tracker.OpAddNote); err != nil {
		return err
	}
	f.Log = append(f.Log, tracker.Note{
		ID: strconv.Itoa(len(f.Log) + 1), TaskID: task.ID, Author: f.Me.Name, AuthorKind: f.Me.Kind,
		Body: body, CreatedAt: f.Now().UTC().Format(time.RFC3339Nano), Internal: true,
	})
	return nil
}

// SetStatus implements tracker.Tracker.
func (f *Fake) SetStatus(_ context.Context, task tracker.Task, status, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.called(tracker.OpSetStatus); err != nil {
		return err
	}
	for i := range f.Items {
		if f.Items[i].ID == task.ID {
			if !f.Desc.CanMove(f.Items[i].Status, status) {
				return fmt.Errorf("cannot go from %s to %s", f.Items[i].Status, status)
			}
			f.Items[i].Status = status
			return nil
		}
	}
	return fmt.Errorf("task %s not found", task.ID)
}

// AddRaw stores a note as someone else wrote it (tests of replay).
func (f *Fake) AddRaw(n tracker.Note) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Log = append(f.Log, n)
}

// Status returns a task's status.
func (f *Fake) Status(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.Items {
		if t.ID == id {
			return t.Status
		}
	}
	return ""
}
