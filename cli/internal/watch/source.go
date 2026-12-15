package watch

import (
	"context"
	"fmt"
	"time"

	"github.com/Avanxo-Technology/hdf/cli/internal/notes"
	"github.com/Avanxo-Technology/hdf/cli/internal/task"
)

// Task is what the view shows of one task: tracker-neutral, so any adapter
// can fill it.
type Task struct {
	Ticket        string
	Title         string
	Status        string // the tracker's own status
	State         string // HDF state, "" before the first event
	BeforeBlocked string
	HP            int
	Attempt       int
	Rejections    int
	Reason        string // last reason given (block, rejection, ...)
	Evidence      string // last evidence given
	Result        string // evaluator's latest result in this evaluation: pass, fail or ""
	Intervals     []notes.Interval
	Warnings      []string
	Closed        bool // closed in HDF terms: counts as points done, never listed
	// Internal: the specialist marked the task internal at ready; it has no
	// client verdict and goes from delivery to closure.
	Internal bool
}

// Source is the adapter between the view and a tracker: it returns the open
// tasks with their HDF history, and the closed tasks of the plans in progress
// (Closed set) so the view can count the points done. Tracker reads any
// tracker through its adapter; Demo makes one up.
type Source interface {
	Tasks(ctx context.Context) ([]Task, error)
}

// ActivitySource returns the agent's activity on one task.
type ActivitySource interface {
	Activity(ticket string, now time.Time) Activity
}

// Tracker reads tasks from the tracker's internal notes (task.Service).
type Tracker struct{ S *task.Service }

// Tasks implements Source.
func (p Tracker) Tasks(ctx context.Context) ([]Task, error) {
	open, closed, err := p.S.Plan(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Task, 0, len(open)+len(closed))
	for _, l := range open {
		out = append(out, FromNotes(l.Task.Ticket, l.Task.Title, l.Task.Status, l.State, l.Warnings))
	}
	for _, l := range closed {
		t := FromNotes(l.Task.Ticket, l.Task.Title, l.Task.Status, l.State, l.Warnings)
		t.Closed = true
		out = append(out, t)
	}
	return out, nil
}

// FromNotes builds a Task from a replayed note history.
func FromNotes(ticket, title, status string, st notes.Task, warnings []string) Task {
	t := Task{
		Ticket: ticket, Title: title, Status: status,
		State: st.State, BeforeBlocked: st.BeforeBlocked, HP: st.HP, Attempt: st.Attempt,
		Result:    st.Result,
		Internal:  st.Internal,
		Intervals: st.Intervals(), Warnings: warnings,
	}
	for _, e := range st.Events {
		if e.Type == "rejection" || e.Rework {
			t.Rejections++
		}
		if e.Evidence != "" {
			t.Evidence = e.Evidence
		}
	}
	if n := len(st.Events); n > 0 {
		// The reason explains the last transition only (a block, a rejection).
		t.Reason = st.Events[n-1].Reason
	}
	return t
}

// Files reads activity from the project's .hdf/activity folder.
type Files struct{ Dir string }

// Activity implements ActivitySource.
func (f Files) Activity(ticket string, now time.Time) Activity {
	return Summarize(ReadActivity(f.Dir, ticket), now)
}

// Demo is a made-up project that moves on its own, to see the view without a
// tracker or an agent (`hdf watch --demo`).
type Demo struct {
	Start time.Time
	// Calm leaves out the blocked task and Done sets how many tasks of the
	// plan are closed (default 2), so panes of a demo wall differ.
	Calm bool
	Done int
}

// demoStep is how long each demo state lasts.
const demoStep = 12 * time.Second

// Tasks implements Source.
func (d Demo) Tasks(ctx context.Context) ([]Task, error) {
	now := time.Now()
	el := now.Sub(d.Start)
	base := d.Start.Add(-5 * time.Hour)

	// DEMO-1 walks the whole flow, with one rejection by the evaluator.
	path := []struct{ to, reason string }{
		{notes.Planning, ""}, {notes.Ready, ""}, {notes.Executing, ""}, {notes.Evaluating, ""},
		{notes.Executing, "criteria_failed"}, {notes.Evaluating, ""}, {notes.AwaitingReview, ""}, {notes.InternalAcceptance, ""},
		{notes.Delivery, ""}, {notes.Verdict, ""},
	}
	n := 2 + int(el/demoStep) // the first two are history
	if n > len(path) {
		n = len(path)
	}
	var evs []notes.Event
	from, attempt := "", 0
	for i := 0; i < n; i++ {
		at := base.Add(time.Duration(i) * 40 * time.Minute)
		if i >= 2 {
			at = d.Start.Add(time.Duration(i-2) * demoStep)
		}
		to := path[i].to
		if to == notes.Executing {
			attempt++
		}
		if to == notes.AwaitingReview {
			// The evaluator records a pass before the task waits for review.
			evs = append(evs, notes.Event{Type: notes.Attempt, From: from, To: from, Fn: "evaluator", Attempt: max(attempt, 1), Result: "pass", At: at.Add(-time.Minute)})
		}
		e := notes.Event{Type: notes.EventType(from, to), From: from, To: to, Fn: "specialist", AuthorKind: "human", Attempt: max(attempt, 1), Reason: path[i].reason, At: at}
		if to == notes.Ready {
			e.HP = 2
		}
		if path[i].reason != "" {
			e.Rework = true
		}
		if to == notes.Delivery {
			e.Evidence = "PR#83"
		}
		evs = append(evs, e)
		from = to
	}
	t1 := FromNotes("DEMO-1", "Image sizes on the equipment page", "in_progress", notes.Replay(evs), nil)

	t2ev := []notes.Event{
		{Type: "start", To: notes.Planning, Fn: "specialist", AuthorKind: "human", Attempt: 1, At: base},
		{Type: "state_change", From: notes.Planning, To: notes.Ready, Fn: "specialist", AuthorKind: "human", Attempt: 1, HP: 3, At: base.Add(30 * time.Minute)},
		{Type: "block", From: notes.Ready, To: notes.Blocked, Fn: "specialist", AuthorKind: "human", Attempt: 1, Reason: "credentials", At: base.Add(2 * time.Hour)},
	}
	t2 := FromNotes("DEMO-2", "Work description for each machine", "blocked", notes.Replay(t2ev), nil)

	t3ev := []notes.Event{{Type: "start", To: notes.Planning, Fn: "planner", Attempt: 1, At: d.Start.Add(-20 * time.Minute)}}
	t3 := FromNotes("DEMO-3", "Service page: equipment rental", "planned", notes.Replay(t3ev), nil)
	t4ev := []notes.Event{
		{Type: "start", To: notes.Planning, Fn: "specialist", AuthorKind: "human", Attempt: 1, At: base},
		{Type: "state_change", From: notes.Planning, To: notes.Ready, Fn: "specialist", AuthorKind: "human", Attempt: 1, HP: 5, At: base.Add(time.Hour)},
		{Type: "state_change", From: notes.Ready, To: notes.Executing, Fn: "generator", Attempt: 1, At: base.Add(3 * time.Hour)},
	}
	t4 := FromNotes("DEMO-4", "Blog article: crane safety", "in_progress", notes.Replay(t4ev), nil)
	// Two tasks of the plan closed earlier: they count as points done.
	closed := func(ticket, title string, hp int) Task {
		t := FromNotes(ticket, title, "done", notes.Replay([]notes.Event{
			{Type: "start", To: notes.Planning, Fn: "specialist", AuthorKind: "human", Attempt: 1, At: base.Add(-48 * time.Hour)},
			{Type: "state_change", From: notes.Planning, To: notes.Ready, Fn: "specialist", AuthorKind: "human", Attempt: 1, HP: hp, At: base.Add(-47 * time.Hour)},
		}), nil)
		t.State, t.Closed = notes.Closure, true
		return t
	}
	// Tracker order, not view order: the view sorts.
	open := []Task{t3, t2, t4, t1}
	if d.Calm {
		open = []Task{t3, t4, t1}
	}
	done := []Task{closed("DEMO-0", "Home page meta descriptions", 3), closed("DEMO-5", "Contact form copy", 2),
		closed("DEMO-6", "Gallery alt texts", 5), closed("DEMO-7", "FAQ page", 3)}
	shown := d.Done
	if shown == 0 {
		shown = 2
	}
	return append(open, done[:min(shown, len(done))]...), nil
}

// Activity implements ActivitySource with made-up tool calls while DEMO-1
// is executing.
func (d Demo) Activity(ticket string, now time.Time) Activity {
	if ticket != "DEMO-1" {
		return Activity{}
	}
	tools := []struct{ tool, cat, area string }{
		{"Read", "read", "internal/views"}, {"Grep", "read", "internal"}, {"Edit", "edit", "internal/views"},
		{"Bash", "test", ""}, {"Bash", "build", ""}, {"mcp__playwright__browser_navigate", "browser", ""},
		{"Bash", "git", ""}, {"Task", "subagent", ""},
	}
	var evs []ActivityEvent
	start := d.Start.Add(-25 * time.Minute)
	i := 0
	for at := start; at.Before(now); at = at.Add(time.Duration(4+i%7) * time.Second * 9) {
		tl := tools[i%len(tools)]
		ev := "post"
		if i%11 == 7 {
			ev = "fail"
		}
		evs = append(evs, ActivityEvent{TS: float64(at.UnixMilli()) / 1000, Ev: ev, Fn: "generator", Session: "demo", ID: fmt.Sprint(i), Tool: tl.tool, Cat: tl.cat, Area: tl.area, MS: int64(300 + (i*977)%14000)})
		if tl.tool == "Task" {
			id := fmt.Sprint("sub", i)
			evs = append(evs,
				ActivityEvent{TS: float64(at.Add(-8*time.Second).UnixMilli()) / 1000, Ev: "sub_start", Session: "demo", ID: id, Agent: "Explore"},
				ActivityEvent{TS: float64(at.UnixMilli()) / 1000, Ev: "sub_stop", Session: "demo", ID: id, Agent: "Explore"})
		}
		i++
	}
	// One subagent is still working, with calls of its own.
	evs = append(evs,
		ActivityEvent{TS: float64(now.Add(-40*time.Second).UnixMilli()) / 1000, Ev: "sub_start", Session: "demo", ID: "open", Agent: "code-reviewer"},
		ActivityEvent{TS: float64(now.Add(-20*time.Second).UnixMilli()) / 1000, Ev: "post", Fn: "generator", Session: "demo", ID: "r1", Tool: "Read", Cat: "read", Area: "internal/views", MS: 400, Agent: "code-reviewer"})
	cur := tools[int(now.Sub(d.Start)/(5*time.Second))%len(tools)]
	evs = append(evs, ActivityEvent{TS: float64(now.Add(-3*time.Second).UnixMilli()) / 1000, Ev: "pre", Fn: "generator", Session: "demo", ID: "now", Tool: cur.tool, Cat: cur.cat, Area: cur.area})
	tok := int64(now.Sub(start).Seconds()) * 120
	evs = append(evs, ActivityEvent{TS: float64(now.Add(-5*time.Second).UnixMilli()) / 1000, Ev: "stop", Session: "demo", Usage: &Usage{In: tok / 10, Out: tok / 20, CacheRead: tok, CacheWrite: tok / 8}})
	return Summarize(evs, now)
}
