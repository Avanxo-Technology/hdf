package notes

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestFormatParseRoundTrip(t *testing.T) {
	in := Event{Type: "state_change", From: Planning, To: Ready, Fn: "specialist", AuthorKind: "human", Attempt: 1, HP: 5, Drive: "D3,R2,I2,V4,E3"}
	body, err := Format(in, "Plan aprobado.")
	if err != nil {
		t.Fatal(err)
	}
	want := "hdf:v1 event=state_change from=planning to=ready fn=specialist attempt=1 rework=false hp=5 drive=D3,R2,I2,V4,E3\nPlan aprobado."
	if body != want {
		t.Fatalf("body:\n%s\nwant:\n%s", body, want)
	}
	out, ok, err := Parse(body)
	if !ok || err != nil {
		t.Fatalf("parse: ok=%v err=%v", ok, err)
	}
	if out.HP != 5 || out.To != Ready || out.From != Planning || out.Drive != in.Drive {
		t.Fatalf("round trip lost data: %+v", out)
	}
}

func TestFormatRejectsSpaces(t *testing.T) {
	if _, err := Format(Event{Type: "block", From: Executing, To: Blocked, Fn: "generator", Attempt: 1, Reason: "no access"}, ""); err == nil {
		t.Fatal("a value with a space must be rejected")
	}
}

func TestParse(t *testing.T) {
	cases := []struct {
		body   string
		ok     bool
		hasErr bool
	}{
		{"Comentario normal", false, false},
		{"hdf:v2 event=start to=planning", false, false},
		{"hdf:v1 event=start to=planning fn=specialist attempt=1 rework=false", true, false},
		{"hdf:v1 event=start to=planning fn=specialist attempt=1", true, true},
		{"hdf:v1 event=start to=nowhere fn=specialist attempt=1 rework=false", true, true},
		{"hdf:v1 event=start to=planning fn=robot attempt=1 rework=false", true, true},
		{"hdf:v1 event=start to=planning fn=specialist attempt=0 rework=false", true, true},
		{"hdf:v1 event=start to=planning to=ready fn=specialist attempt=1 rework=false", true, true},
		{"hdf:v1 event=start to=planning fn=specialist attempt=1 rework=false color=red", true, true},
	}
	for _, c := range cases {
		_, ok, err := Parse(c.body)
		if ok != c.ok || (err != nil) != c.hasErr {
			t.Errorf("Parse(%q) ok=%v err=%v, want ok=%v err=%v", c.body, ok, err, c.ok, c.hasErr)
		}
	}
}

// write simulates the CLI: validate, then record the note with a time.
func write(t *testing.T, task *Task, r Request, at time.Time) Event {
	t.Helper()
	e, err := task.Next(r, true)
	if err != nil {
		t.Fatalf("Next(%+v) from %q: %v", r, task.State, err)
	}
	body, err := Format(e, "")
	if err != nil {
		t.Fatal(err)
	}
	parsed, ok, err := Parse(body)
	if !ok || err != nil {
		t.Fatalf("written note does not parse: %v", err)
	}
	parsed.At = at
	parsed.AuthorKind = "human"
	*task = Replay(append(history(task), parsed))
	if len(task.Invalid) > 0 {
		t.Fatalf("written note rejected on replay: %v", task.Invalid)
	}
	return parsed
}

// history is every note of a replayed task: transitions and evaluations.
func history(task *Task) []Event {
	return append(append([]Event(nil), task.Events...), task.Evaluations...)
}

// pass records a passing evaluation, as the evaluator's attempt note.
func pass(t *testing.T, task *Task, at time.Time) {
	t.Helper()
	e, err := task.Verdict("pass", "https://github.com/o/r/pull/9")
	if err != nil {
		t.Fatal(err)
	}
	e.At = at
	*task = Replay(append(history(task), e))
	if task.Result != "pass" || len(task.Invalid) > 0 {
		t.Fatalf("pass rejected on replay: %v", task.Invalid)
	}
}

func TestFullFlowWithRejectionAndBlock(t *testing.T) {
	t0 := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	at := func(h int) time.Time { return t0.Add(time.Duration(h) * time.Hour) }
	var task Task

	write(t, &task, Request{To: Planning, Fn: "specialist"}, at(0))
	if _, err := task.Next(Request{To: Ready, Fn: "specialist"}, true); err == nil {
		t.Fatal("ready without HP must fail")
	}
	if _, err := task.Next(Request{To: Ready, Fn: "specialist", HP: 5}, true); err == nil {
		t.Fatal("HP without DRIVE must fail")
	}
	write(t, &task, Request{To: Ready, Fn: "specialist", HP: 5, Drive: "D3,R2,I2,V4,E3"}, at(1))
	if _, err := task.Next(Request{To: Executing, Fn: "evaluator"}, true); err == nil {
		t.Fatal("the evaluator must not start execution")
	}
	e := write(t, &task, Request{To: Executing, Fn: "generator"}, at(2))
	if e.Type != "state_change" || e.Attempt != 1 || e.Rework {
		t.Fatalf("first execution: %+v", e)
	}
	b := write(t, &task, Request{To: Blocked, Fn: "generator", Reason: "missing_access"}, at(3))
	if b.Type != "block" {
		t.Fatalf("block event: %+v", b)
	}
	if _, err := task.Next(Request{To: Evaluating, Fn: "evaluator"}, true); err == nil {
		t.Fatal("a blocked task must return to the state it came from")
	}
	u := write(t, &task, Request{To: Executing, Fn: "generator"}, at(4))
	if u.Type != "unblock" || u.Attempt != 1 {
		t.Fatalf("unblock: %+v", u)
	}
	write(t, &task, Request{To: Evaluating, Fn: "evaluator"}, at(5))
	if _, err := task.Next(Request{To: Executing, Fn: "generator"}, true); err == nil {
		t.Fatal("a rejection needs a reason")
	}
	r := write(t, &task, Request{To: Executing, Fn: "generator", Reason: "criteria_failed"}, at(6))
	if r.Type != "rejection" || r.Attempt != 2 || !r.Rework {
		t.Fatalf("rejection: %+v", r)
	}
	write(t, &task, Request{To: Evaluating, Fn: "evaluator"}, at(7))
	if _, err := task.Next(Request{To: AwaitingReview, Fn: "evaluator"}, true); err == nil {
		t.Fatal("a task waits for review only after a pass")
	}
	if _, err := task.Next(Request{To: InternalAcceptance, Fn: "specialist"}, true); err == nil {
		t.Fatal("internal acceptance starts from awaiting_review, not from evaluating")
	}
	pass(t, &task, at(7).Add(30*time.Minute))
	if _, err := task.Next(Request{To: AwaitingReview, Fn: "specialist"}, true); err == nil {
		t.Fatal("only the evaluator moves a task to awaiting_review")
	}
	write(t, &task, Request{To: AwaitingReview, Fn: "evaluator"}, at(7).Add(31*time.Minute))
	write(t, &task, Request{To: InternalAcceptance, Fn: "specialist"}, at(8))
	ia := write(t, &task, Request{To: Delivery, Fn: "specialist", Evidence: "https://github.com/o/r/pull/9"}, at(9))
	if ia.Type != "internal_acceptance" {
		t.Fatalf("internal acceptance: %+v", ia)
	}
	write(t, &task, Request{To: Verdict, Fn: "specialist"}, at(10))
	if _, err := task.Next(Request{To: Executing, Fn: "generator", Reason: "client_rejected"}, true); err == nil {
		t.Fatal("a client rejection must not reopen the task (core rule 14)")
	}
	end := write(t, &task, Request{To: Closure, Fn: "specialist"}, at(11))
	if end.Type != "verdict" {
		t.Fatalf("verdict -> closure: %+v", end)
	}
	if _, err := task.Next(Request{To: Cancelled, Fn: "specialist", Reason: "x"}, true); err == nil {
		t.Fatal("a closed task cannot change")
	}
	if task.HP != 5 || task.Attempt != 2 {
		t.Fatalf("final task: hp=%d attempt=%d", task.HP, task.Attempt)
	}

	iv := task.Intervals()
	if iv[0].State != Planning || !iv[0].Start.Equal(at(0)) || !iv[0].End.Equal(at(1)) {
		t.Fatalf("planning interval: %+v", iv[0])
	}
	if last := iv[len(iv)-1]; last.State != Closure || !last.End.IsZero() {
		t.Fatalf("last interval: %+v", last)
	}
}

func TestHPFrozen(t *testing.T) {
	var task Task
	write(t, &task, Request{To: Planning, Fn: "specialist"}, time.Unix(0, 0))
	write(t, &task, Request{To: Ready, Fn: "specialist", HP: 5, Drive: "D3,R2,I2,V4,E3"}, time.Unix(1, 0))
	if _, err := task.Next(Request{To: Executing, Fn: "generator", HP: 8, Drive: "D4,R2,I2,V4,E3"}, true); err == nil {
		t.Fatal("the generator must not change HP")
	}
	if _, err := task.Next(Request{To: Executing, Fn: "generator", HP: 8, Drive: "D4,R2,I2,V4,E3", Reason: "scope_change"}, true); err == nil ||
		!strings.Contains(err.Error(), "frozen") {
		t.Fatalf("scope change by the generator must fail as frozen: %v", err)
	}
}

func TestExecutionWithoutHP(t *testing.T) {
	// Notes written by hand can reach ready without HP; the agent still refuses.
	task := Replay([]Event{
		{Type: "start", To: Planning, Fn: "specialist", AuthorKind: "human", Attempt: 1, At: time.Unix(0, 0)},
		{Type: "state_change", From: Planning, To: Ready, Fn: "specialist", AuthorKind: "human", Attempt: 1, At: time.Unix(1, 0)},
	})
	if task.State != Ready {
		t.Fatalf("state %q", task.State)
	}
	if _, err := task.Next(Request{To: Executing, Fn: "generator"}, true); err == nil {
		t.Fatal("execution without HP must fail")
	}
	if _, err := task.Next(Request{To: Executing, Fn: "generator"}, false); err != nil {
		t.Fatalf("with the rule off it must pass: %v", err)
	}
}

func TestReplayIgnoresInvalidNotes(t *testing.T) {
	task := Replay([]Event{
		{NoteID: "1", Type: "start", To: Planning, Fn: "specialist", AuthorKind: "human", Attempt: 1, At: time.Unix(0, 0)},
		{NoteID: "2", Type: "state_change", From: Ready, To: Executing, Fn: "generator", Attempt: 1, At: time.Unix(1, 0)},
		{NoteID: "3", Type: "state_change", From: Planning, To: Ready, Fn: "specialist", AuthorKind: "human", Attempt: 1, HP: 3, At: time.Unix(2, 0)},
	})
	if task.State != Ready || len(task.Invalid) != 1 || !strings.Contains(task.Invalid[0], "note 2") {
		t.Fatalf("state=%q invalid=%v", task.State, task.Invalid)
	}
}

func TestReplaySortsByTime(t *testing.T) {
	task := Replay([]Event{
		{NoteID: "2", Type: "state_change", From: Planning, To: Ready, Fn: "specialist", AuthorKind: "human", Attempt: 1, HP: 3, At: time.Unix(2, 0)},
		{NoteID: "1", Type: "start", To: Planning, Fn: "specialist", AuthorKind: "human", Attempt: 1, At: time.Unix(1, 0)},
	})
	if task.State != Ready || len(task.Invalid) != 0 {
		t.Fatalf("state=%q invalid=%v", task.State, task.Invalid)
	}
}

func TestReplayIgnoresSpecialistNotesFromBots(t *testing.T) {
	task := Replay([]Event{
		{NoteID: "1", Type: "start", To: Planning, Fn: "specialist", AuthorKind: "human", Attempt: 1, At: time.Unix(0, 0)},
		{NoteID: "2", Type: "state_change", From: Planning, To: Ready, Fn: "specialist", AuthorKind: "bot", Attempt: 1, HP: 1, At: time.Unix(1, 0)},
	})
	if task.State != Planning || task.HP != 0 || len(task.Invalid) != 1 || !strings.Contains(task.Invalid[0], "note 2") {
		t.Fatalf("state=%q hp=%d invalid=%v", task.State, task.HP, task.Invalid)
	}
}

// toEvaluating replays a task up to evaluating, attempt 1.
func toEvaluating() []Event {
	return []Event{
		{NoteID: "1", Type: "start", To: Planning, Fn: "specialist", AuthorKind: "human", Attempt: 1, At: time.Unix(0, 0)},
		{NoteID: "2", Type: "state_change", From: Planning, To: Ready, Fn: "specialist", AuthorKind: "human", Attempt: 1, HP: 1, At: time.Unix(1, 0)},
		{NoteID: "3", Type: "state_change", From: Ready, To: Executing, Fn: "generator", AuthorKind: "bot", Attempt: 1, At: time.Unix(2, 0)},
		{NoteID: "4", Type: "state_change", From: Executing, To: Evaluating, Fn: "evaluator", AuthorKind: "bot", Attempt: 1, At: time.Unix(3, 0)},
	}
}

func TestVerdictNote(t *testing.T) {
	task := Replay(toEvaluating())
	e, err := task.Verdict("pass", "https://example.test/pr/1")
	if err != nil {
		t.Fatal(err)
	}
	body, err := Format(e, "Criterion 1: ok")
	if err != nil {
		t.Fatal(err)
	}
	want := "hdf:v1 event=attempt from=evaluating to=evaluating fn=evaluator attempt=1 rework=false evidence=https://example.test/pr/1\nresult: pass\nCriterion 1: ok"
	if body != want {
		t.Fatalf("body:\n%s", body)
	}
	got, ok, err := Parse(body)
	if !ok || err != nil || got.Result != "pass" || got.Type != Attempt {
		t.Fatalf("parse: %+v %v %v", got, ok, err)
	}
	got.NoteID, got.AuthorKind, got.At = "5", "bot", time.Unix(4, 0)
	r := Replay(append(toEvaluating(), got))
	if r.State != Evaluating || r.Result != "pass" || len(r.Evaluations) != 1 || len(r.Events) != 4 || len(r.Invalid) != 0 {
		t.Fatalf("replay: state %s result %q evals %d events %d invalid %v", r.State, r.Result, len(r.Evaluations), len(r.Events), r.Invalid)
	}
	if n := len(r.Intervals()); n != 4 {
		t.Fatalf("a verdict must not add a state interval: %d", n)
	}

	// A new evaluation clears the result.
	back := Event{NoteID: "6", Type: "rejection", From: Evaluating, To: Executing, Fn: "specialist", AuthorKind: "human", Attempt: 2, Rework: true, Reason: "criteria_failed", At: time.Unix(5, 0)}
	again := Event{NoteID: "7", Type: "state_change", From: Executing, To: Evaluating, Fn: "evaluator", AuthorKind: "bot", Attempt: 2, At: time.Unix(6, 0)}
	if r := Replay(append(toEvaluating(), got, back, again)); r.Result != "" || len(r.Invalid) != 0 {
		t.Fatalf("result after a new evaluation: %q %v", r.Result, r.Invalid)
	}
}

func TestVerdictRules(t *testing.T) {
	evs := toEvaluating()
	early := Replay(evs[:3])
	if _, err := early.Verdict("pass", "u"); err == nil {
		t.Fatal("a verdict outside evaluating must fail")
	}
	task := Replay(evs)
	if _, err := task.Verdict("maybe", "u"); err == nil {
		t.Fatal("unknown result must fail")
	}
	if _, err := task.Verdict("pass", ""); err == nil {
		t.Fatal("a verdict without evidence must fail")
	}
	bad := Event{NoteID: "5", Type: Attempt, From: Evaluating, To: Evaluating, Fn: "generator", AuthorKind: "bot", Attempt: 1, Result: "pass", At: time.Unix(4, 0)}
	if r := Replay(append(evs, bad)); r.Result != "" || len(r.Invalid) != 1 {
		t.Fatalf("a generator verdict must be ignored: %q %v", r.Result, r.Invalid)
	}
	if _, _, err := Parse("hdf:v1 event=attempt from=evaluating to=evaluating fn=evaluator attempt=1 rework=false\nlooks good"); err == nil {
		t.Fatal("an attempt note without a result line must not parse")
	}
}

func TestLegacyAcceptanceStaysValid(t *testing.T) {
	evs := toEvaluating()
	old := Event{NoteID: "9", Type: "state_change", From: Evaluating, To: InternalAcceptance, Fn: "specialist", AuthorKind: "human", Attempt: 1, At: time.Unix(10, 0)}
	r := Replay(append(evs, old))
	if r.State != InternalAcceptance || len(r.Invalid) != 0 {
		t.Fatalf("an old direct acceptance must replay: %s %v", r.State, r.Invalid)
	}
}

// toVerdict replays a task up to verdict, attempt 1.
func toVerdict() []Event {
	evs := toEvaluating()
	pass := Event{NoteID: "5", Type: Attempt, From: Evaluating, To: Evaluating, Fn: "evaluator", AuthorKind: "bot", Attempt: 1, Result: "pass", At: time.Unix(4, 0)}
	return append(evs, pass,
		Event{NoteID: "6", Type: "state_change", From: Evaluating, To: AwaitingReview, Fn: "evaluator", AuthorKind: "bot", Attempt: 1, At: time.Unix(5, 0)},
		Event{NoteID: "7", Type: "state_change", From: AwaitingReview, To: InternalAcceptance, Fn: "specialist", AuthorKind: "human", Attempt: 1, At: time.Unix(6, 0)},
		Event{NoteID: "8", Type: "internal_acceptance", From: InternalAcceptance, To: Delivery, Fn: "specialist", AuthorKind: "human", Attempt: 1, At: time.Unix(7, 0)},
		Event{NoteID: "9", Type: "state_change", From: Delivery, To: Verdict, Fn: "specialist", AuthorKind: "human", Attempt: 1, At: time.Unix(8, 0)},
	)
}

func TestClientRejectionOpensNewTask(t *testing.T) {
	task := Replay(toVerdict())
	if task.State != Verdict || len(task.Invalid) != 0 {
		t.Fatalf("setup: %s %v", task.State, task.Invalid)
	}
	if _, err := task.Next(Request{To: Executing, Fn: "generator", Reason: "client_change"}, true); err == nil {
		t.Fatal("a client rejection must not return the task to executing")
	}
	old := Event{NoteID: "10", Type: "verdict", From: Verdict, To: Executing, Fn: "generator", AuthorKind: "bot", Attempt: 2, Rework: true, At: time.Unix(9, 0)}
	if r := Replay(append(toVerdict(), old)); r.State != Executing || len(r.Invalid) != 0 {
		t.Fatalf("an old verdict -> executing note must replay: %s %v", r.State, r.Invalid)
	}

	var fresh Task
	e, err := fresh.Next(Request{To: Planning, Fn: "specialist", Previous: "ABC-15"}, true)
	if err != nil {
		t.Fatal(err)
	}
	body, err := Format(e, "")
	if err != nil || body != "hdf:v1 event=start to=planning fn=specialist attempt=1 rework=false prev=ABC-15" {
		t.Fatalf("start note: %q %v", body, err)
	}
	got, _, err := Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	got.AuthorKind, got.At = "human", time.Unix(0, 0)
	r := Replay([]Event{got})
	if r.Previous != "ABC-15" || len(r.Invalid) != 0 {
		t.Fatalf("previous task: %q %v", r.Previous, r.Invalid)
	}
	if _, err := r.Next(Request{To: Ready, Fn: "specialist", HP: 3, Drive: "D1,R2,I2,V3,E2", Previous: "ABC-15"}, true); err == nil {
		t.Fatal("prev goes only on the first note")
	}
}

func TestReleaseEvents(t *testing.T) {
	body := "hdf:v1 event=approval from=verdict to=verdict fn=specialist attempt=1 rework=false content=abc123 approval=https://github.com/o/r/pull/9#pullrequestreview-1 approver=substitute irreversible=false"
	ap, ok, err := Parse(body)
	if !ok || err != nil || ap.Content != "abc123" || ap.Approver != "substitute" || ap.Irreversible != "false" {
		t.Fatalf("parse approval: %+v %v %v", ap, ok, err)
	}
	if again, err := Format(ap, ""); err != nil || again != body {
		t.Fatalf("format approval: %q %v", again, err)
	}
	ap.NoteID, ap.AuthorKind, ap.At = "20", "human", time.Unix(20, 0)
	dep := Event{NoteID: "21", Type: "deployment", From: Verdict, To: Verdict, Fn: "specialist", AuthorKind: "human", Attempt: 1, Content: "abc123", Evidence: "https://ci.test/run/1", At: time.Unix(21, 0)}
	r := Replay(append(toVerdict(), ap, dep))
	if r.State != Verdict || len(r.Releases) != 2 || len(r.Invalid) != 0 || len(r.Events) != 8 {
		t.Fatalf("releases must not change the state: %s releases %d events %d invalid %v", r.State, len(r.Releases), len(r.Events), r.Invalid)
	}

	bad := []Event{
		{Type: "approval", From: Verdict, To: Verdict, Fn: "generator", AuthorKind: "bot", Attempt: 1, Content: "abc", Approval: "u"},
		{Type: "approval", From: Verdict, To: Verdict, Fn: "specialist", AuthorKind: "bot", Attempt: 1, Content: "abc", Approval: "u"},
		{Type: "approval", From: Verdict, To: Verdict, Fn: "specialist", AuthorKind: "human", Attempt: 1, Content: "abc"},
		{Type: "integration", From: Delivery, To: Verdict, Fn: "specialist", AuthorKind: "human", Attempt: 1, Content: "abc", Evidence: "u"},
		{Type: "rollback", From: Verdict, To: Verdict, Fn: "specialist", AuthorKind: "human", Attempt: 1, Signal: "error_rate"},
		{Type: "deployment", From: Verdict, To: Verdict, Fn: "specialist", AuthorKind: "human", Attempt: 1, Content: "abc", Evidence: "u", Approver: "specialist"},
	}
	for i, b := range bad {
		b.NoteID, b.At = fmt.Sprint(30+i), time.Unix(int64(30+i), 0)
		if r := Replay(append(toVerdict(), b)); len(r.Releases) != 0 || len(r.Invalid) != 1 {
			t.Fatalf("bad release %d must be ignored: %+v %v", i, b, r.Invalid)
		}
	}
	if _, _, err := Parse("hdf:v1 event=approval from=verdict to=verdict fn=specialist attempt=1 rework=false approver=agent"); err == nil {
		t.Fatal("an unknown approver must not parse")
	}
}

func TestInternalTask(t *testing.T) {
	t0 := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	at := func(h int) time.Time { return t0.Add(time.Duration(h) * time.Hour) }
	var task Task
	write(t, &task, Request{To: Planning, Fn: "specialist"}, at(0))
	if _, err := task.Next(Request{To: Ready, Fn: "planner", HP: 2, Drive: "D1,R2,I1,V1,E1", Internal: true}, true); err == nil {
		t.Fatal("only the specialist marks a task internal")
	}
	r := write(t, &task, Request{To: Ready, Fn: "specialist", HP: 2, Drive: "D1,R2,I1,V1,E1", Internal: true}, at(1))
	if !r.Internal || !task.Internal {
		t.Fatalf("internal at ready: %+v %v", r, task.Internal)
	}
	if _, err := task.Next(Request{To: Executing, Fn: "generator", Internal: true}, true); err == nil {
		t.Fatal("internal goes only on the note that enters ready")
	}
	write(t, &task, Request{To: Executing, Fn: "generator"}, at(2))
	write(t, &task, Request{To: Evaluating, Fn: "evaluator"}, at(3))
	v, _ := task.Verdict("pass", "https://github.com/o/r/pull/1")
	v.At, v.AuthorKind = at(4), "bot"
	task = Replay(append(history(&task), v))
	write(t, &task, Request{To: AwaitingReview, Fn: "evaluator"}, at(5))
	write(t, &task, Request{To: InternalAcceptance, Fn: "specialist"}, at(6))
	write(t, &task, Request{To: Delivery, Fn: "specialist"}, at(7))
	if _, err := task.Next(Request{To: Verdict, Fn: "specialist"}, true); err == nil {
		t.Fatal("an internal task has no client verdict")
	}
	e := write(t, &task, Request{To: Closure, Fn: "specialist"}, at(8))
	if e.Type != "end" || task.State != Closure {
		t.Fatalf("internal closure: %+v %s", e, task.State)
	}

	client := Replay(toVerdict()[:len(toVerdict())-1]) // in delivery
	if client.State != Delivery || client.Internal {
		t.Fatalf("setup: %s %v", client.State, client.Internal)
	}
	if _, err := client.Next(Request{To: Closure, Fn: "specialist"}, true); err == nil {
		t.Fatal("a client task gets the client's verdict before closure")
	}
	forged := Event{NoteID: "x", Type: "end", From: Delivery, To: Closure, Fn: "specialist", AuthorKind: "human", Attempt: 1, At: time.Unix(20, 0)}
	if r := Replay(append(toVerdict()[:len(toVerdict())-1], forged)); r.State != Delivery || len(r.Invalid) != 1 {
		t.Fatalf("a delivery -> closure note on a client task must not replay: %s %v", r.State, r.Invalid)
	}
}

func TestNoteText(t *testing.T) {
	e := Event{Type: "state_change", From: Planning, To: Ready, Fn: "specialist", Attempt: 1, HP: 2, Drive: "D1,R2,I1,V1,E1", Internal: true}
	body, err := Format(e, "Internal task.\nNo client.")
	if err != nil || !strings.Contains(body, " internal=true") {
		t.Fatalf("format: %q %v", body, err)
	}
	got, _, err := Parse(body)
	if err != nil || !got.Internal || got.Text != "Internal task.\nNo client." {
		t.Fatalf("parse: %+v %v", got, err)
	}
	a := Event{Type: Attempt, From: Evaluating, To: Evaluating, Fn: "evaluator", Attempt: 1, Result: "fail", Evidence: "https://github.com/o/r/pull/1"}
	body, _ = Format(a, "Criterion 1 fails: two rows for /contacto.")
	if got, _, err := Parse(body); err != nil || got.Text != "Criterion 1 fails: two rows for /contacto." {
		t.Fatalf("attempt text: %q %v", got.Text, err)
	}
	if _, _, err := Parse("hdf:v1 event=state_change from=planning to=ready fn=specialist attempt=1 rework=false internal=false"); err == nil {
		t.Fatal("internal=false is not written")
	}
}

func TestNeedsQAAndReassign(t *testing.T) {
	t0 := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	at := func(h int) time.Time { return t0.Add(time.Duration(h) * time.Hour) }
	var task Task
	write(t, &task, Request{To: Planning, Fn: "specialist"}, at(0))
	if _, err := task.Next(Request{To: Ready, Fn: "planner", HP: 2, Drive: "D1,R2,I1,V1,E1", NeedsQA: true}, true); err == nil {
		t.Fatal("only the specialist marks a task as needing QA")
	}
	write(t, &task, Request{To: Ready, Fn: "specialist", HP: 2, Drive: "D1,R2,I1,V1,E1", NeedsQA: true}, at(1))
	if !task.NeedsQA {
		t.Fatal("qa at ready")
	}
	write(t, &task, Request{To: Executing, Fn: "generator"}, at(2))

	if _, err := task.Next(Request{To: Ready, Fn: "specialist"}, true); err == nil || !strings.Contains(err.Error(), "--reason reassigned") {
		t.Fatalf("a reassignment needs its reason: %v", err)
	}
	if _, err := task.Next(Request{To: Ready, Fn: "generator", Reason: Reassigned}, true); err == nil {
		t.Fatal("only the specialist reassigns")
	}
	if _, err := task.Next(Request{To: Ready, Fn: "specialist", Reason: Reassigned, Internal: true}, true); err == nil {
		t.Fatal("a reassignment keeps the marks")
	}
	e := write(t, &task, Request{To: Ready, Fn: "specialist", Reason: Reassigned}, at(3))
	if e.From != Executing || task.State != Ready || !task.NeedsQA || task.Attempt != 1 {
		t.Fatalf("reassigned: %+v %s qa=%v attempt=%d", e, task.State, task.NeedsQA, task.Attempt)
	}
	write(t, &task, Request{To: Executing, Fn: "generator"}, at(4))
	if task.Attempt != 1 {
		t.Fatalf("a reassignment is not a new attempt: %d", task.Attempt)
	}

	forged := append(history(&task), Event{NoteID: "f", Type: "state_change", From: Executing, To: Ready, Fn: "specialist", AuthorKind: "human", Attempt: 1, At: at(5)})
	if r := Replay(forged); r.State != Executing || len(r.Invalid) != 1 {
		t.Fatalf("executing -> ready without reason must not replay: %s %v", r.State, r.Invalid)
	}
	body, _ := Format(Event{Type: "state_change", From: Planning, To: Ready, Fn: "specialist", Attempt: 1, NeedsQA: true}, "")
	if got, _, err := Parse(body); err != nil || !got.NeedsQA || !strings.Contains(body, " qa=true") {
		t.Fatalf("qa round trip: %q %+v %v", body, got, err)
	}
}

func TestRemark(t *testing.T) {
	evs := toVerdict()
	evs = append(evs, Event{NoteID: "10", Type: "verdict", From: Verdict, To: Closure, Fn: "specialist", AuthorKind: "human", Attempt: 1, At: time.Unix(9, 0)})
	task := Replay(evs)
	if task.State != Closure {
		t.Fatalf("setup: %s %v", task.State, task.Invalid)
	}
	if _, err := task.Remark("specialist", " "); err == nil {
		t.Fatal("a remark needs text")
	}
	e, err := task.Remark("specialist", "Production data is done.")
	if err != nil || e.From != Closure || e.To != Closure {
		t.Fatalf("remark after closure: %+v %v", e, err)
	}
	body, err := Format(e, "Production data is done.")
	if err != nil {
		t.Fatal(err)
	}
	parsed, _, err := Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	parsed.NoteID, parsed.AuthorKind, parsed.At = "11", "human", time.Unix(10, 0)
	got := Replay(append(evs, parsed))
	if got.State != Closure || len(got.Remarks) != 1 || got.Remarks[0].Text != "Production data is done." || len(got.Invalid) != 0 {
		t.Fatalf("replay: %s %+v %v", got.State, got.Remarks, got.Invalid)
	}
	parsed.AuthorKind = "bot"
	if r := Replay(append(evs, parsed)); len(r.Remarks) != 0 || len(r.Invalid) != 1 {
		t.Fatalf("a specialist remark by a bot must not count: %+v", r.Invalid)
	}
	if _, err := (&Task{}).Remark("specialist", "x"); err == nil {
		t.Fatal("a remark needs a task with notes")
	}
}

func TestInternalAtDelivery(t *testing.T) {
	inDelivery := toVerdict()[:len(toVerdict())-1]
	task := Replay(inDelivery)
	if task.State != Delivery || task.Internal {
		t.Fatalf("setup: %s %v", task.State, task.Internal)
	}
	for _, c := range []struct {
		r    Request
		want string
	}{
		{Request{To: Closure, Fn: "specialist", Internal: true}, "needs a reason"},
		{Request{To: Closure, Fn: "specialist", Internal: true, NeedsQA: true, Reason: "no_client"}, "go on the note that enters ready"},
		{Request{To: Verdict, Fn: "specialist", Internal: true, Reason: "no_client"}, "go on the note that enters ready"},
	} {
		if _, err := task.Next(c.r, true); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%+v: %v", c.r, err)
		}
	}
	e, err := task.Next(Request{To: Closure, Fn: "specialist", Internal: true, Reason: "no_client"}, true)
	if err != nil || !e.Internal || e.Type != "end" {
		t.Fatalf("internal at delivery: %+v %v", e, err)
	}
	body, err := Format(e, "Internal tool: no client gives a verdict.")
	if err != nil {
		t.Fatal(err)
	}
	parsed, _, err := Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	parsed.NoteID, parsed.AuthorKind, parsed.At = "20", "human", time.Unix(20, 0)
	got := Replay(append(inDelivery, parsed))
	if got.State != Closure || !got.Internal || len(got.Invalid) != 0 {
		t.Fatalf("replay: %s %v %v", got.State, got.Internal, got.Invalid)
	}
	parsed.Reason = ""
	if r := Replay(append(inDelivery, parsed)); r.State != Delivery || len(r.Invalid) != 1 {
		t.Fatalf("a late internal note without a reason must not replay: %s %v", r.State, r.Invalid)
	}
}

func TestReleaseNote(t *testing.T) {
	task := Replay(toVerdict()[:len(toVerdict())-1]) // in delivery, attempt 1
	if task.Deployed() {
		t.Fatal("no deployment yet")
	}
	if _, err := task.Release(Event{Type: "deploy"}); err == nil {
		t.Fatal("unknown release event")
	}
	if _, err := task.Release(Event{Type: "deployment", Content: "3f2a9c1"}); err == nil || !strings.Contains(err.Error(), "needs evidence") {
		t.Fatalf("a deployment needs evidence: %v", err)
	}
	e, err := task.Release(Event{Type: "deployment", Content: "3f2a9c1", Evidence: "https://example.test/deploys/7"})
	if err != nil || e.Fn != "specialist" || e.From != Delivery || e.To != Delivery || e.Attempt != task.Attempt {
		t.Fatalf("deployment: %+v %v", e, err)
	}
	body, err := Format(e, "")
	if err != nil {
		t.Fatal(err)
	}
	parsed, _, err := Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	parsed.NoteID, parsed.AuthorKind, parsed.At = "20", "human", time.Unix(20, 0)
	got := Replay(append(toVerdict()[:len(toVerdict())-1], parsed))
	if !got.Deployed() || len(got.Invalid) != 0 {
		t.Fatalf("replay: %v %v", got.Releases, got.Invalid)
	}
}
