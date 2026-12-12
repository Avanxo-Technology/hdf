package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Avanxo-Technology/hdf/cli/tracker"
	"github.com/Avanxo-Technology/hdf/cli/tracker/trackertest"
)

// uuid makes an id shaped like Plane's.
func uuid(i int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", i) }

func fixture(t *testing.T, items int) (*fakePlane, *plane) {
	t.Helper()
	f := newFakePlane("tok")
	t.Cleanup(f.Server.Close)
	for i := 1; i <= items; i++ {
		f.Items = append(f.Items, map[string]any{"id": uuid(i), "name": fmt.Sprintf("Item %d", i), "sequence_id": i, "state_id": "s-todo", "project_id": project})
	}
	p, err := newPlane(tracker.Config{"url": f.Server.URL + "/api/v2", "workspace": ws, "project": project, "bots": " Agent@Example.test "}, "tok")
	if err != nil {
		t.Fatal(err)
	}
	p.c.Sleep = func(time.Duration) {}
	return f, p
}

func TestPlaneKeepsTheContract(t *testing.T) {
	_, p := fixture(t, 3)
	trackertest.Contract(t, trackertest.Fixture{Tracker: p, Ticket: "ABC-2", MoveTo: "In Progress", Unknown: "ABC-99"})
}

func TestPlanePagesAndKinds(t *testing.T) {
	f, p := fixture(t, 250)
	ctx := context.Background()
	ts, err := p.Tasks(ctx)
	if err != nil || len(ts) != 250 || ts[249].Ticket != "ABC-250" || ts[0].Status != "Todo" {
		t.Fatalf("tasks: %d %v", len(ts), err)
	}
	// The token's account is in bots by email; another account is a person.
	if id, err := p.Whoami(ctx); err != nil || id.Kind != tracker.Bot {
		t.Fatalf("whoami: %+v %v", id, err)
	}
	f.Comments[uuid(1)] = []map[string]any{{"id": "c-9", "comment_html": "<p>a &amp; b</p><p>c<br/>d</p>", "access": "EXTERNAL",
		"actor": map[string]any{"id": "u-person", "email": "someone@example.test"}, "created_at": "2026-12-12T09:00:00Z"}}
	ns, err := p.Notes(ctx, ts[:1])
	if err != nil || len(ns) != 1 {
		t.Fatalf("notes: %+v %v", ns, err)
	}
	if n := ns[0]; n.Internal || n.AuthorKind != tracker.Human || n.Body != "a & b\nc\nd" {
		t.Fatalf("note: %+v", n)
	}
}

func TestPlaneRefusals(t *testing.T) {
	f, p := fixture(t, 1)
	ctx := context.Background()
	task, err := p.Find(ctx, "abc-1")
	if err != nil {
		t.Fatal(err)
	}
	f.Public = true
	if err := p.AddNote(ctx, task, "hdf:v1"); err == nil || !strings.Contains(err.Error(), "not INTERNAL") {
		t.Fatalf("public comment: %v", err)
	}
	f.Deny = true
	if err := p.SetStatus(ctx, task, "Done", ""); err == nil || !strings.Contains(err.Error(), "does not allow") {
		t.Fatalf("denied: %v", err)
	}
	if _, err := p.Find(ctx, "../x"); err == nil {
		t.Fatal("a path must not reach Plane")
	}
	f.Items = append(f.Items, map[string]any{"id": uuid(999), "sequence_id": 7, "state_id": "s-todo", "project_id": "other"})
	if _, err := p.Find(ctx, uuid(999)); err == nil || !strings.Contains(err.Error(), "another Plane project") {
		t.Fatalf("other project: %v", err)
	}
}

func TestPlaneRetriesAndToken(t *testing.T) {
	f, p := fixture(t, 1)
	ctx := context.Background()
	f.Throttle = 2
	if _, err := p.Tasks(ctx); err != nil {
		t.Fatalf("after 429: %v", err)
	}
	p.c.Token = "wrong"
	if _, err := p.Whoami(ctx); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("bad token: %v", err)
	}
	p.c.Token = ""
	if _, err := p.Whoami(ctx); err == nil || !strings.Contains(err.Error(), tokenEnv) {
		t.Fatalf("no token: %v", err)
	}
	noBots, _ := newPlane(tracker.Config{"url": f.Server.URL + "/api/v2", "workspace": ws, "project": project}, "tok")
	if _, err := noBots.Whoami(ctx); err == nil || !strings.Contains(err.Error(), "bots") {
		t.Fatalf("whoami without bots: %v", err)
	}
	if _, err := noBots.Notes(ctx, []tracker.Task{{ID: uuid(1)}}); err == nil || !strings.Contains(err.Error(), "bots") {
		t.Fatalf("notes without bots: %v", err)
	}
	if _, err := newPlane(tracker.Config{"workspace": "a/b"}, ""); err == nil {
		t.Fatal("a workspace with a path must fail")
	}
	d, _ := (&plane{host: "api.plane.so"}).Describe(ctx)
	if d.Hosts[0] != "api.plane.so" || d.TokenEnv != tokenEnv {
		t.Fatalf("describe: %+v", d)
	}
	q, _ := newPlane(tracker.Config{"workspace": ws}, "")
	if q.c.Base != "https://api.plane.so/api/v2" {
		t.Fatal(q.c.Base)
	}
	if _, err := q.Tasks(ctx); err == nil || !strings.Contains(err.Error(), "tracker_project_id") {
		t.Fatalf("no project: %v", err)
	}
}
