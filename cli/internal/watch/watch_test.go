package watch

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Avanxo-Technology/hdf/cli/internal/notes"
)

func at(base time.Time, s float64) float64 {
	return float64(base.UnixMilli())/1000 + s
}

func TestSummarize(t *testing.T) {
	now := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	b := now.Add(-10 * time.Minute)
	evs := []ActivityEvent{
		{TS: at(b, 0), Ev: "pre", ID: "1", Tool: "Bash", Cat: "test", Fn: "generator", Session: "s1"},
		{TS: at(b, 5), Ev: "post", ID: "1", Tool: "Bash", Cat: "test", MS: 5000, Session: "s1"},
		{TS: at(b, 6), Ev: "pre", ID: "2", Tool: "Edit", Session: "s1"},
		{TS: at(b, 7), Ev: "fail", ID: "2", Tool: "Edit", MS: 300, Session: "s1"},
		{TS: at(b, 8), Ev: "sub_start", Agent: "Explore", Session: "s1"},
		{TS: at(b, 9), Ev: "stop", Session: "s1", Usage: &Usage{In: 10, Out: 5}},
		{TS: at(b, 10), Ev: "stop", Session: "s1", Usage: &Usage{In: 100, Out: 50}}, // replaces s1's count
		{TS: at(b, 11), Ev: "stop", Session: "s2", Usage: &Usage{In: 1, CacheRead: 9}},
		{TS: at(b, 590), Ev: "pre", ID: "3", Tool: "Bash", Cat: "build", Session: "s2"},
		{TS: at(b, -3600), Ev: "pre", ID: "old", Tool: "Bash", Session: "s0"}, // never ended, stale
		{TS: at(b, 1), Ev: "pre", ID: "denied", Tool: "Bash", Session: "s1"},  // closed by s1's stop
	}
	a := Summarize(evs, now)
	if a.Tools != 2 || a.Errors != 1 || a.Subagents != 1 {
		t.Fatalf("counts: tools %d errors %d subagents %d", a.Tools, a.Errors, a.Subagents)
	}
	if len(a.Running) != 1 || a.Running[0].Cat != "build" {
		t.Fatalf("running: %+v", a.Running)
	}
	if a.Busy != 5300*time.Millisecond {
		t.Fatalf("busy %v", a.Busy)
	}
	if a.Tokens.Total() != 160 || a.Sessions != 3 {
		t.Fatalf("tokens %+v sessions %d", a.Tokens, a.Sessions)
	}
	if a.Recent[0].OK || a.Recent[0].Tool != "Edit" {
		t.Fatalf("newest first, failed Edit: %+v", a.Recent[0])
	}
	if a.PerMinute[Minutes-10] != 2 {
		t.Fatalf("per minute: %v", a.PerMinute)
	}
	if a.Fn != "generator" {
		t.Fatalf("fn %q", a.Fn)
	}
	if a.CatBusy["test"] != 5*time.Second || a.CatBusy["other"] != 300*time.Millisecond {
		t.Fatalf("time by category: %v", a.CatBusy)
	}
}

func TestOpenSubagents(t *testing.T) {
	now := time.Now()
	b := now.Add(-time.Minute)
	a := Summarize([]ActivityEvent{
		{TS: at(b, 0), Ev: "sub_start", ID: "x", Agent: "Explore"},
		{TS: at(b, 1), Ev: "sub_start", ID: "y", Agent: "reviewer"},
		{TS: at(b, 9), Ev: "sub_stop", ID: "x", Agent: "Explore"},
	}, now)
	if len(a.Subs) != 1 || a.Subs[0].Agent != "reviewer" || a.Subagents != 2 {
		t.Fatalf("subs %+v, started %d", a.Subs, a.Subagents)
	}
}

func TestParseActivitySkipsBadLines(t *testing.T) {
	in := "{\"ts\":1,\"ev\":\"post\"}\nnot json\n{\"ts\":2}\n{\"ts\":3,\"ev\":\"pre\""
	if got := ParseActivity(strings.NewReader(in)); len(got) != 1 {
		t.Fatalf("got %d events", len(got))
	}
}

func TestReadActivityTail(t *testing.T) {
	dir := t.TempDir()
	path, ok := ActivityFile(dir, "ABC-24")
	if !ok {
		t.Fatal("ticket refused")
	}
	if err := os.MkdirAll(strings.TrimSuffix(path, "/ABC-24.jsonl"), 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"ts":1,"ev":"post","tool":"Bash","ms":1}` + "\n"
	n := maxRead/len(line) + 100
	if err := os.WriteFile(path, []byte(strings.Repeat(line, n)), 0o644); err != nil {
		t.Fatal(err)
	}
	got := ReadActivity(dir, "ABC-24")
	if len(got) == 0 || len(got) >= n {
		t.Fatalf("read %d of %d lines: want only the tail", len(got), n)
	}
	for _, bad := range []string{"../x-1", "ABC-24/../../a", "", "LNE"} {
		if _, ok := ActivityFile(dir, bad); ok {
			t.Fatalf("ticket %q accepted", bad)
		}
	}
}

func TestFromNotesAndTimes(t *testing.T) {
	b := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	evs := []notes.Event{
		{Type: "start", To: notes.Planning, Fn: "specialist", AuthorKind: "human", Attempt: 1, At: b},
		{Type: "state_change", From: notes.Planning, To: notes.Ready, Fn: "specialist", AuthorKind: "human", Attempt: 1, HP: 2, At: b.Add(time.Hour)},
		{Type: "state_change", From: notes.Ready, To: notes.Executing, Fn: "generator", Attempt: 1, At: b.Add(2 * time.Hour)},
		{Type: "state_change", From: notes.Executing, To: notes.Evaluating, Fn: "evaluator", Attempt: 1, At: b.Add(3 * time.Hour)},
		{Type: "rejection", From: notes.Evaluating, To: notes.Executing, Fn: "generator", Attempt: 2, Rework: true, Reason: "criteria_failed", At: b.Add(4 * time.Hour)},
	}
	st := notes.Replay(evs)
	if len(st.Invalid) > 0 {
		t.Fatal(st.Invalid)
	}
	tk := FromNotes("ABC-1", "x", "in_progress", st, nil)
	if tk.Rejections != 1 || tk.Reason != "criteria_failed" || tk.HP != 2 || FlowIndex(tk) != 3 {
		t.Fatalf("%+v", tk)
	}
	times := TimeInStates(tk, b.Add(5*time.Hour))
	got := map[string]time.Duration{}
	for _, s := range times {
		got[s.State] = s.Dur
	}
	if got[notes.Executing] != 2*time.Hour || got[notes.Planning] != time.Hour || !times[len(times)-2].Open {
		t.Fatalf("%+v", times)
	}
}

func TestWIPAndGauge(t *testing.T) {
	ts := []Task{{State: notes.Executing, HP: 3}, {State: notes.Blocked, HP: 5}, {State: notes.Ready, HP: 2}}
	if WIP(ts, true) != 8 || WIP(ts, false) != 3 {
		t.Fatal("wip")
	}
	th := NewTheme(false)
	if g := Gauge(8, 10, th); !strings.Contains(g, "▰▰▰▰▰▰▰▰▱▱ 8/10 HP") {
		t.Fatalf("gauge %q", g)
	}
	if Gauge(3, 0, th) != "" {
		t.Fatal("no limit, no gauge")
	}
}

func TestDur(t *testing.T) {
	for d, want := range map[time.Duration]string{
		45 * time.Second: "45s", 18 * time.Minute: "18m", 125 * time.Minute: "2h05m", 27 * time.Hour: "1d3h",
	} {
		if got := Dur(d); got != want {
			t.Errorf("Dur(%v) = %q, want %q", d, got, want)
		}
	}
}

// demoModel is the model fed with the demo source, as after a few seconds.
func demoModel(w, h, view int) *Model {
	d := Demo{Start: time.Now().Add(-30 * time.Second)}
	m := New(Options{Project: "demo", Tasks: d, Activity: d, TZ: time.UTC, WIPLimit: 10, BlockedInWIP: true, Anim: true, Color: true})
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	ts, _ := d.Tasks(context.Background())
	m.Update(tasksMsg{tasks: ts, at: time.Now()})
	for i := 0; i < 40; i++ {
		m.Update(tickMsg(time.Now()))
	}
	m.view = view
	return m
}

// TestRenderSizes renders the demo at many sizes (small tmux panes to wide
// screens) in both views: every line fits the width, the screen has exactly
// the height, and each size shows what it must. HDF_WATCH_PRINT=1 prints them.
func TestRenderSizes(t *testing.T) {
	cases := []struct {
		w, h, view int
		want       []string
		not        []string
	}{
		{40, 10, viewTasks, []string{"DEMO-1", "DEMO-2", "calls"}, []string{"Time in each step"}},
		{60, 14, viewTasks, []string{"DEMO-1", "DEMO-3", "████"}, []string{"Agents now"}},
		{80, 24, viewTasks, []string{"Agents at work (2)", "Waiting for a person (1)", "Selected task", "WIP"}, nil},
		{100, 45, viewTasks, []string{"Time in each step", "Where the time went", "Agent work on this task", "Now ", "Next "}, nil},
		{140, 45, viewTasks, []string{"Selected task", "Time in each step", " │ ", "In step"}, nil},
		{60, 24, viewAgents, []string{"Orchestration", "Generator", "├─▶"}, nil},
		{100, 30, viewAgents, []string{"Orchestration", "├─▶", "└─ ", "code-re", "Agents, last 30 min"}, nil},
		{140, 45, viewAgents, []string{"Who", "Doing now", "Calls per minute", "Last calls, all agents", "└─◀"}, []string{"(generator)"}},
		{140, 40, viewBoard, []string{"Points", "5 done", "Who's on", "Specialist 1 waiting", "evaluating", "1 task · 3 HP", "✖ credentials", "Next  Evaluator checks the criteria", "Agents now"}, nil},
		{100, 30, viewBoard, []string{"executing", "DEMO-4 5 HP", "Next"}, nil},
		{80, 24, viewBoard, []string{"◉ ready  1 · 3 HP", "DEMO-2  3 HP", "5/15 HP done"}, nil},
		{50, 14, viewBoard, []string{"5/15 HP done", "DEMO-1"}, []string{"Who's on"}},
	}
	for _, c := range cases {
		m := demoModel(c.w, c.h, c.view)
		out := m.Render()
		lines := strings.Split(out, "\n")
		if len(lines) != c.h {
			t.Errorf("%dx%d view %d: %d lines", c.w, c.h, c.view, len(lines))
		}
		for _, line := range lines {
			if lw := ansi.StringWidth(line); lw > c.w {
				t.Errorf("%dx%d view %d: line is %d wide: %q", c.w, c.h, c.view, lw, ansi.Strip(line))
			}
		}
		plain := ansi.Strip(out)
		for _, s := range c.want {
			if !strings.Contains(plain, s) {
				t.Errorf("%dx%d view %d: %q missing", c.w, c.h, c.view, s)
			}
		}
		for _, s := range c.not {
			if strings.Contains(plain, s) {
				t.Errorf("%dx%d view %d: %q should not show", c.w, c.h, c.view, s)
			}
		}
		if m.tasks[0].Ticket != "DEMO-1" || m.selT != "DEMO-1" {
			t.Errorf("the task the agent works on must be first and selected, got %s/%s", m.tasks[0].Ticket, m.selT)
		}
		if os.Getenv("HDF_WATCH_PRINT") != "" {
			t.Logf("%dx%d view %d:\n%s", c.w, c.h, c.view, plain)
		}
	}
}

func TestFit(t *testing.T) {
	secs := []section{{0, []string{"a", "b"}}, {3, []string{"c"}}, {1, []string{"d", "e"}}}
	if got := strings.Join(fit(secs, 10), "|"); got != "a|b||c||d|e" {
		t.Fatalf("all fit: %q", got)
	}
	if got := strings.Join(fit(secs, 5), "|"); got != "a|b||d|e" {
		t.Fatalf("drop prio 3 first: %q", got)
	}
	if got := strings.Join(fit(secs, 1), "|"); got != "a" {
		t.Fatalf("cut what must stay: %q", got)
	}
}

func TestSortActiveFirst(t *testing.T) {
	now := time.Now()
	ts := []Task{
		{Ticket: "A-1", State: notes.Planning}, {Ticket: "A-2", State: notes.Blocked},
		{Ticket: "A-3", State: notes.Executing}, {Ticket: "A-4", State: notes.Ready},
		{Ticket: "A-5", State: notes.Evaluating}, {Ticket: "A-6", State: notes.Verdict},
	}
	act := map[string]Activity{"A-5": {LastAt: now.Add(-time.Minute)}}
	SortTasks(ts, act, now)
	var got []string
	for _, x := range ts {
		got = append(got, x.Ticket)
	}
	if want := "A-5 A-3 A-6 A-2 A-4 A-1"; strings.Join(got, " ") != want {
		t.Fatalf("order %v, want %s", got, want)
	}
}

func TestSessionEndStopsWorking(t *testing.T) {
	now := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	b := now.Add(-2 * time.Minute)
	evs := []ActivityEvent{
		{TS: at(b, 0), Ev: "pre", ID: "1", Tool: "Bash", Fn: "evaluator", Session: "s1"},
		{TS: at(b, 1), Ev: "post", ID: "1", Tool: "Bash", Session: "s1"},
		{TS: at(b, 2), Ev: "pre", ID: "denied", Tool: "Bash", Session: "s1"}, // no post
		{TS: at(b, 3), Ev: "end", Session: "s1"},
		{TS: at(b, 4), Ev: "post", ID: "late", Tool: "Read", Session: "s1"}, // late async post
	}
	a := Summarize(evs, now)
	if !a.Ended || len(a.Running) != 0 {
		t.Fatalf("end must close the session: ended %v running %+v", a.Ended, a.Running)
	}
	if Working(a, now) {
		t.Fatal("an ended session within idleAfter must not count as working")
	}
	task := Task{Ticket: "ABC-1", State: notes.Evaluating}
	if w := Waiting(task, a); w != "WAITING FOR THE SPECIALIST" {
		t.Fatalf("waiting: %q", w)
	}
	task.State = notes.InternalAcceptance
	if w := Waiting(task, a); w != "" {
		t.Fatalf("internal acceptance is the specialist's own state: %q", w)
	}

	task = Task{State: notes.Evaluating, Result: "pass"}
	if w := Waiting(task, Activity{}); w != "EVALUATED PASS · WAITING FOR THE SPECIALIST" {
		t.Fatalf("recorded result: %q", w)
	}

	// A new call after the stop means the agent works again.
	evs = append(evs, ActivityEvent{TS: at(b, 60), Ev: "pre", ID: "2", Tool: "Bash", Session: "s2"})
	a = Summarize(evs, now)
	if a.Ended || !Working(a, now) || Waiting(Task{State: notes.Evaluating}, a) != "" {
		t.Fatalf("new session: ended %v working %v", a.Ended, Working(a, now))
	}
}

// TestWallSizes renders the wall view in tmux-pane sizes: every line fits,
// the screen has exactly the height, alerts and the pane title follow the
// blocked task.
func TestWallSizes(t *testing.T) {
	cases := []struct {
		w, h int
		want []string
	}{
		{94, 22, []string{"✖ demo · 1 alert", "███", "5 of 15 HP done", "Who's on", "DEMO-2 blocked", "In execution"}},
		{66, 16, []string{"✖ demo", "███", "DEMO-2 blocked"}},
		{60, 12, []string{"33%", "DEMO-2 blocked"}},
		{40, 8, []string{"33%", "DEMO-2 blocked"}},
	}
	for _, c := range cases {
		m := demoModel(c.w, c.h, viewTasks)
		m.o.Wall = true
		out := m.Render()
		lines := strings.Split(out, "\n")
		if len(lines) != c.h {
			t.Errorf("%dx%d: %d lines", c.w, c.h, len(lines))
		}
		for _, l := range lines {
			if lw := ansi.StringWidth(l); lw > c.w {
				t.Errorf("%dx%d: line %d wide: %q", c.w, c.h, lw, ansi.Strip(l))
			}
		}
		plain := ansi.Strip(out)
		for _, s := range c.want {
			if !strings.Contains(plain, s) {
				t.Errorf("%dx%d: %q missing\n%s", c.w, c.h, s, plain)
			}
		}
		if got := m.wallTitle(); got != "✖ demo · 1 alert" {
			t.Errorf("title %q", got)
		}
	}
	// A task in delivery waits for the specialist: it gets its own block.
	m := demoModel(94, 26, viewTasks)
	m.o.Wall = true
	m.tasks = append(m.tasks, Task{Ticket: "DEMO-9", Title: "Footer links", State: notes.Delivery, HP: 1})
	if plain := ansi.Strip(m.Render()); !strings.Contains(plain, "With the specialist") || !strings.Contains(plain, "DEMO-9") || !strings.Contains(plain, "Specialist delivers to the client") {
		t.Errorf("specialist block missing:\n%s", plain)
	}
	calm := Demo{Start: time.Now(), Calm: true}
	ts, _ := calm.Tasks(context.Background())
	if as := Alerts(ts, nil, time.Now(), 0, 10); worst(as) == levelBad {
		t.Errorf("a calm demo has no blocked task: %+v", as)
	}
}

func TestCountPoints(t *testing.T) {
	open := []Task{
		{State: notes.Planning}, {State: notes.Ready, HP: 3}, {State: notes.Executing, HP: 5},
		{State: notes.Blocked, BeforeBlocked: notes.Evaluating, HP: 2}, {State: notes.Blocked, BeforeBlocked: notes.Ready, HP: 1},
	}
	closed := []Task{{State: notes.Closure, HP: 4, Closed: true}}
	p := CountPoints(open, closed)
	if p != (Points{Done: 4, Flow: 7, Todo: 4, NoHP: 1}) || p.Total() != 15 {
		t.Fatalf("%+v", p)
	}
	th := NewTheme(false)
	if l := PointsLine(p, 140, th); !strings.Contains(l, "27% done") || !strings.Contains(l, "1 task without HP") {
		t.Fatalf("%q", l)
	}
	if l := PointsLine(Points{}, 80, th); !strings.Contains(l, "no HP estimated yet") {
		t.Fatalf("%q", l)
	}
}

func TestNextStepAndWrap(t *testing.T) {
	if got := NextStep(Task{State: notes.Blocked, Reason: "credentials"}); got != "Specialist removes the block: credentials" {
		t.Fatal(got)
	}
	if got := NextStep(Task{State: notes.Evaluating, Result: "pass"}); !strings.Contains(got, "Specialist reads") {
		t.Fatal(got)
	}
	// The last line keeps what fits and ends with … when text is left over.
	if got := strings.Join(wrap("Work description for each machine", 14, 2), "|"); got != "Work|description f…" {
		t.Fatal(got)
	}
	if got := strings.Join(wrap("Short title", 20, 2), "|"); got != "Short title" {
		t.Fatal(got)
	}
}

func TestStepToMovesAcrossColumns(t *testing.T) {
	m := demoModel(140, 40, viewBoard)
	m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	if m.selT != "DEMO-4" { // evaluating -> executing
		t.Fatalf("left from DEMO-1: %s", m.selT)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	if m.selT != "DEMO-3" {
		t.Fatalf("two more left: %s", m.selT)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	if m.selT != "DEMO-3" {
		t.Fatalf("left of the first column stays: %s", m.selT)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	if m.selT != "DEMO-2" {
		t.Fatalf("right: %s", m.selT)
	}
}

// What the earlier views showed stays: the reason of the last return in
// Tasks, and the selected task in Agents.
func TestSelectedTaskKeepsDetail(t *testing.T) {
	m := demoModel(100, 45, viewTasks)
	m.tasks[m.sel].Rejections, m.tasks[m.sel].Reason = 1, "images too large"
	if plain := ansi.Strip(m.Render()); !strings.Contains(plain, "Last sent back: images too large") {
		t.Errorf("last return missing:\n%s", plain)
	}
	m = demoModel(140, 45, viewAgents)
	tk := m.tasks[m.sel].Ticket
	if plain := ansi.Strip(m.Render()); !strings.Contains(plain, "Selected  "+tk) {
		t.Errorf("selected task missing in Agents:\n%s", plain)
	}
}

func TestWaitingTimeIsApart(t *testing.T) {
	t0 := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	iv := func(state string, from, to time.Duration) notes.Interval {
		return notes.Interval{State: state, Attempt: 1, Start: t0.Add(from), End: t0.Add(to)}
	}
	task := Task{Ticket: "ABC-1", State: notes.Delivery, Intervals: []notes.Interval{
		iv(notes.Ready, 0, 35*time.Minute),
		iv(notes.Executing, 35*time.Minute, 65*time.Minute),
		iv(notes.Evaluating, 65*time.Minute, 75*time.Minute),
		iv(notes.AwaitingReview, 75*time.Minute, 3*time.Hour),
		iv(notes.InternalAcceptance, 3*time.Hour, 3*time.Hour+20*time.Minute),
		{State: notes.Delivery, Attempt: 1, Start: t0.Add(3*time.Hour + 20*time.Minute)},
	}}
	now := t0.Add(8*time.Hour + 20*time.Minute)
	work, wait := Split(TimeInStates(task, now))
	if work != time.Hour || wait != 35*time.Minute+105*time.Minute+5*time.Hour {
		t.Fatalf("work %v, waiting %v", work, wait)
	}
	out := ansi.Strip(Bars(task, Activity{}, now, 0, 100, false, NewTheme(false)))
	if !strings.Contains(out, "work 1h00m · waiting 7h20m") || !strings.Contains(out, "waiting for client") || !strings.Contains(out, "waited for specialist") {
		t.Fatalf("bars:\n%s", out)
	}
	// The work scale: executing (the longest work) fills its bar, and the
	// five-hour delivery does not grow past it.
	var exec, deliv int
	for _, l := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(strings.TrimSpace(l), "executing"):
			exec = strings.Count(l, "█")
		case strings.HasPrefix(strings.TrimSpace(l), "delivery"):
			deliv = strings.Count(l, "▒")
		}
	}
	if exec == 0 || deliv != exec {
		t.Fatalf("executing %d cells, delivery %d:\n%s", exec, deliv, out)
	}
}

// awaiting_review waits for the specialist; a failed evaluation goes back to
// the generator.
func TestAwaitingReviewAndFail(t *testing.T) {
	now := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
	ar := Task{Ticket: "X-1", State: notes.AwaitingReview, HP: 2,
		Intervals: []notes.Interval{{State: notes.AwaitingReview, Start: now.Add(-30 * time.Hour)}}}
	if NextStep(ar) != "Specialist starts the review" || holder(ar) != "Specialist" || Group(ar, Activity{}, now) != groupPerson {
		t.Fatalf("awaiting_review: %q %q %d", NextStep(ar), holder(ar), Group(ar, Activity{}, now))
	}
	if as := Alerts([]Task{ar}, nil, now, 0, 0); len(as) != 1 || !strings.Contains(as[0].Text, "waits for review") {
		t.Fatalf("alerts %+v", as)
	}
	fail := Task{Ticket: "X-2", State: notes.Evaluating, Result: "fail", HP: 1}
	if NextStep(fail) != "Generator reworks what failed" || holder(fail) != "Generator" || Group(fail, Activity{}, now) != groupAgents {
		t.Fatalf("fail: %q %q", NextStep(fail), holder(fail))
	}
}

// A short board shows the cards that fit, the selected one among them, and
// how many more there are.
func TestBoardOverflowKeepsSelected(t *testing.T) {
	now := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
	ts := []Task{
		{Ticket: "A-1", Title: "one", State: notes.Executing, HP: 1},
		{Ticket: "A-2", Title: "two", State: notes.Executing, HP: 1},
		{Ticket: "A-3", Title: "three", State: notes.Executing, HP: 1},
	}
	plain := ansi.Strip(strings.Join(Board(ts, nil, now, "A-3", 0, 100, 10, false, NewTheme(false)), "\n"))
	if !strings.Contains(plain, "A-3") || !strings.Contains(plain, "+2 more") || strings.Contains(plain, "A-2") {
		t.Fatalf("overflow:\n%s", plain)
	}
}

func TestOutsideHDF(t *testing.T) {
	now := time.Now()
	out := Task{Ticket: "ABC-20", Status: "planned"}
	ready := Task{Ticket: "ABC-2", State: notes.Ready, Status: "scheduled"}
	if !Outside(out) || Outside(ready) || Group(out, Activity{}, now) != groupOutside || Group(ready, Activity{}, now) == groupOutside {
		t.Fatal("a task without HDF notes is outside HDF, in its own group")
	}
	ts := []Task{out, ready}
	SortTasks(ts, nil, now)
	if ts[0].Ticket != "ABC-2" {
		t.Fatal("tasks outside HDF go last")
	}
	if inStepText(out, 0) != "—" {
		t.Fatal("a task outside HDF has no time in step")
	}
	if got := ansi.Strip(StateText(out, NewTheme(false))); got != "outside HDF · tracker: planned" {
		t.Fatalf("state text: %q", got)
	}
}

func TestReadActivityOfEveryEnvironment(t *testing.T) {
	dir := t.TempDir()
	for f, ts := range map[string]string{".hdf/activity": "2", ".hdf/environments/b/activity": "3", ".hdf/environments/a/activity": "1"} {
		p := filepath.Join(dir, f)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "ABC-15.jsonl"), []byte(`{"ts":`+ts+`,"ev":"pre"}`+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := ReadActivity(dir, "ABC-15")
	if len(got) != 3 || got[0].TS != 1 || got[2].TS != 3 {
		t.Fatalf("activity %+v", got)
	}
}
