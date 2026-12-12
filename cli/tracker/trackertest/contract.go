package trackertest

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Avanxo-Technology/hdf/cli/tracker"
)

// Fixture is a tracker with one known task, for Contract.
type Fixture struct {
	Tracker tracker.Tracker
	// Ticket of a task that exists, and a status it may move to.
	Ticket, MoveTo string
	// Unknown is a ticket that does not exist.
	Unknown string
}

var envRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]{2,63}$`)

// Contract checks that a tracker keeps the hdf-tracker/v1 contract. Every
// adapter runs it in its tests, against its tracker or a faithful fake.
func Contract(t *testing.T, fx Fixture) {
	t.Helper()
	ctx := context.Background()
	tr := fx.Tracker

	d, err := tr.Describe(ctx)
	if err != nil {
		t.Fatalf("describe: %v", err)
	}
	if d.Name == "" || !envRE.MatchString(d.TokenEnv) || d.TokenHelp == "" || len(d.Hosts) == 0 {
		t.Fatalf("describe needs a name, a token variable, help for the token and the hosts: %+v", d)
	}

	id, err := tr.Whoami(ctx)
	if err != nil || id.ID == "" || (id.Kind != tracker.Human && id.Kind != tracker.Bot) {
		t.Fatalf("whoami: %+v %v", id, err)
	}

	tasks, err := tr.Tasks(ctx)
	if err != nil {
		t.Fatalf("tasks: %v", err)
	}
	ids := map[string]bool{}
	var task tracker.Task
	for _, x := range tasks {
		if x.ID == "" || x.Ticket == "" || ids[x.ID] {
			t.Fatalf("tasks need a unique id and a ticket: %+v", x)
		}
		ids[x.ID] = true
		if x.Ticket == fx.Ticket {
			task = x
		}
	}
	if task.ID == "" {
		t.Fatalf("tasks: %s is missing", fx.Ticket)
	}

	for _, ref := range []string{fx.Ticket, task.ID} {
		got, err := tr.Find(ctx, ref)
		if err != nil || got.ID != task.ID || got.Ticket != task.Ticket {
			t.Fatalf("find %s: %+v %v", ref, got, err)
		}
	}
	if _, err := tr.Find(ctx, fx.Unknown); err == nil {
		t.Fatalf("find %s must fail", fx.Unknown)
	}

	body := "hdf:v1 event=start to=planning fn=specialist attempt=1 rework=false\nA line for people & <tags> stay as text."
	if err := tr.AddNote(ctx, task, body); err != nil {
		t.Fatalf("add_note: %v", err)
	}
	notes, err := tr.Notes(ctx, []tracker.Task{task})
	if err != nil {
		t.Fatalf("notes: %v", err)
	}
	i := slices.IndexFunc(notes, func(n tracker.Note) bool { return strings.TrimSpace(n.Body) == body })
	if i < 0 {
		t.Fatalf("notes: the note just written is missing or changed: %+v", notes)
	}
	n := notes[i]
	if !n.Internal || n.TaskID != task.ID || n.ID == "" || (n.AuthorKind != tracker.Human && n.AuthorKind != tracker.Bot) {
		t.Fatalf("note: internal, task, id and author kind: %+v", n)
	}
	if _, err := time.Parse(time.RFC3339, n.CreatedAt); err != nil {
		t.Fatalf("note created_at must be RFC 3339: %q", n.CreatedAt)
	}
	if none, err := tr.Notes(ctx, nil); err != nil || len(none) != 0 {
		t.Fatalf("notes of no task: %v %v", none, err)
	}

	if err := tr.SetStatus(ctx, task, fx.MoveTo, ""); err != nil {
		t.Fatalf("set_status %s: %v", fx.MoveTo, err)
	}
	if got, err := tr.Find(ctx, fx.Ticket); err != nil || got.Status != fx.MoveTo {
		t.Fatalf("after set_status: %+v %v", got, err)
	}
}
