// Package notes reads and writes the HDF task state machine kept in the
// tracker's internal notes (plugins/hdf-tools/telemetry/EVENTS.md).
package notes

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Marker starts the first line of every telemetry note.
const Marker = "hdf:v1"

// Attempt is the core event type the evaluator writes when it finishes an
// evaluation. It does not change the state.
const Attempt = "attempt"

// Remark is the event of a note for people that keeps the state, e.g. a
// correction after closure.
const Remark = "remark"

// Reassigned is the reason of executing -> ready: the specialist gives the
// task to another person because the one who executed it is away.
const Reassigned = "reassigned"

// NoRelease is the reason of a move to delivery with nothing to deploy, when
// the profile asks for a deployment note first
// (workflow.delivery_needs_deployment).
const NoRelease = "no_release"

// Results are the evaluation results an attempt note can carry.
var Results = []string{"pass", "fail"}

const resultPrefix = "result: "

// HDF states, in flow order.
const (
	Backlog            = "backlog"
	Planning           = "planning"
	Ready              = "ready"
	Executing          = "executing"
	Evaluating         = "evaluating"
	AwaitingReview     = "awaiting_review" // hdf state; HDF v0.10.4 §6 lets the profile define states
	InternalAcceptance = "internal_acceptance"
	Delivery           = "delivery"
	Verdict            = "verdict"
	Closure            = "closure"
	Blocked            = "blocked"
	Cancelled          = "cancelled"
)

// States lists every HDF state in flow order.
var States = []string{Backlog, Planning, Ready, Executing, Evaluating, AwaitingReview, InternalAcceptance, Delivery, Verdict, Closure, Blocked, Cancelled}

// Agent functions (core telemetry schema agent_function).
var Functions = []string{"planner", "generator", "evaluator", "specialist"}

// Releases are the core release events (HDF core rules 6 to 12). They copy
// into the task what the protected control and the protected mechanism did,
// outside the agent's session. A person writes them as the specialist; an
// agent never does. They do not change the state.
var Releases = []string{"approval", "approval_invalidated", "integration", "deployment", "rollback", "correction"}

// Approvers are the core approver_role values.
var Approvers = []string{"specialist", "substitute"}

// flow holds the forward and return transitions. Blocked and cancelled are
// handled apart because they can be entered from almost any state.
var flow = map[string][]string{
	"":                 {Backlog, Planning},
	Backlog:            {Planning},
	Planning:           {Ready},
	Ready:              {Executing},
	Executing:          {Evaluating, Ready}, // ready: the specialist reassigns it (--reason reassigned)
	Evaluating:         {Executing, AwaitingReview},
	AwaitingReview:     {InternalAcceptance},
	InternalAcceptance: {Executing, Delivery},
	Delivery:           {Verdict, Closure}, // closure only for an internal task
	Verdict:            {Closure},          // a client rejection opens a new task (rule 24)
}

// writers says which agent functions may write the note that enters a state.
var writers = map[string][]string{
	Backlog:            {"specialist"},
	Planning:           {"specialist", "planner"},
	Ready:              {"specialist"},
	Executing:          {"generator"},
	Evaluating:         {"evaluator"},
	AwaitingReview:     {"evaluator"},
	InternalAcceptance: {"specialist"},
	Delivery:           {"specialist"},
	Verdict:            {"specialist"},
	Closure:            {"specialist"},
	Blocked:            Functions,
	Cancelled:          {"specialist"},
}

// Event is one telemetry note.
type Event struct {
	Type     string
	From     string
	To       string
	Fn       string
	Attempt  int
	Rework   bool
	HP       int
	Drive    string
	Reason   string
	Evidence string
	// Result of an evaluation ("pass" or "fail"), on attempt events only. The
	// core schema has no field for it, so it travels in the note text, on a
	// "result: pass" line right after the marker line.
	Result string
	// Previous is the task a client rejection replaced (previous_task_id), on
	// the start note of the new task only (rule 24).
	Previous string
	// Release fields (rules 6 to 12): content_id, approval_ref, approver_role,
	// irreversible, rollback_signal and target_version.
	Content      string
	Approval     string
	Approver     string
	Irreversible string // "true" or "false"; empty when not given
	Signal       string
	Target       string
	// Internal marks, on the note that enters ready, a task with no client:
	// internal development. It goes from delivery to closure, without a
	// client verdict. Only the specialist sets it.
	Internal bool
	// NeedsQA marks, on the note that enters ready, a task whose criteria are
	// checked in the QA environment: the handoff starts the Evaluator only
	// after the work is merged into the QA branch and deployed. Only the
	// specialist sets it.
	NeedsQA bool
	// Text is what the note says for people, after the marker line (and after
	// the result line of an attempt): e.g. the Evaluator's findings.
	Text string

	// Filled from the tracker note, not from its text.
	NoteID     string
	Author     string
	AuthorKind string // "human" or "bot", from the tracker (tracker.Human, tracker.Bot)
	At         time.Time
}

var valueRE = regexp.MustCompile(`^[A-Za-z0-9_.:/#?&=,%+-]+$`)

// Format renders the note body: the marker line, then optional text for people.
func Format(e Event, text string) (string, error) {
	pairs := [][2]string{{"event", e.Type}}
	if e.From != "" {
		pairs = append(pairs, [2]string{"from", e.From})
	}
	pairs = append(pairs,
		[2]string{"to", e.To},
		[2]string{"fn", e.Fn},
		[2]string{"attempt", strconv.Itoa(e.Attempt)},
		[2]string{"rework", strconv.FormatBool(e.Rework)},
	)
	if e.HP > 0 {
		pairs = append(pairs, [2]string{"hp", strconv.Itoa(e.HP)})
	}
	if e.Internal {
		pairs = append(pairs, [2]string{"internal", "true"})
	}
	if e.NeedsQA {
		pairs = append(pairs, [2]string{"qa", "true"})
	}
	for _, p := range [][2]string{{"drive", e.Drive}, {"reason", e.Reason}, {"evidence", e.Evidence},
		{"prev", e.Previous}, {"content", e.Content}, {"approval", e.Approval}, {"approver", e.Approver},
		{"irreversible", e.Irreversible}, {"signal", e.Signal}, {"target", e.Target}} {
		if p[1] != "" {
			pairs = append(pairs, p)
		}
	}
	var b strings.Builder
	b.WriteString(Marker)
	for _, p := range pairs {
		if !valueRE.MatchString(p[1]) {
			return "", fmt.Errorf("value of %s has characters a note cannot hold: %q", p[0], p[1])
		}
		fmt.Fprintf(&b, " %s=%s", p[0], p[1])
	}
	if e.Type == Attempt {
		if !contains(Results, e.Result) {
			return "", fmt.Errorf("result must be one of %s", strings.Join(Results, ", "))
		}
		b.WriteString("\n" + resultPrefix + e.Result)
	}
	if t := strings.TrimSpace(text); t != "" {
		b.WriteString("\n")
		b.WriteString(t)
	}
	return b.String(), nil
}

// Parse reads a note body. ok is false when the note has no marker (it is not
// telemetry); err is set when it has the marker but does not parse.
func Parse(body string) (e Event, ok bool, err error) {
	first, _, _ := strings.Cut(strings.TrimSpace(body), "\n")
	fields := strings.Fields(first)
	if len(fields) == 0 || fields[0] != Marker {
		return e, false, nil
	}
	seen := map[string]bool{}
	for _, f := range fields[1:] {
		k, v, found := strings.Cut(f, "=")
		if !found || v == "" {
			return e, true, fmt.Errorf("bad pair %q", f)
		}
		if seen[k] {
			return e, true, fmt.Errorf("key %s twice", k)
		}
		seen[k] = true
		switch k {
		case "event":
			e.Type = v
		case "from":
			e.From = v
		case "to":
			e.To = v
		case "fn":
			e.Fn = v
		case "attempt":
			if e.Attempt, err = strconv.Atoi(v); err != nil || e.Attempt < 1 {
				return e, true, fmt.Errorf("bad attempt %q", v)
			}
		case "rework":
			if e.Rework, err = strconv.ParseBool(v); err != nil {
				return e, true, fmt.Errorf("bad rework %q", v)
			}
		case "hp":
			if e.HP, err = strconv.Atoi(v); err != nil || e.HP < 1 {
				return e, true, fmt.Errorf("bad hp %q", v)
			}
		case "drive":
			e.Drive = v
		case "reason":
			e.Reason = v
		case "evidence":
			e.Evidence = v
		case "prev":
			e.Previous = v
		case "content":
			e.Content = v
		case "approval":
			e.Approval = v
		case "approver":
			if !contains(Approvers, v) {
				return e, true, fmt.Errorf("bad approver %q", v)
			}
			e.Approver = v
		case "irreversible":
			if v != "true" && v != "false" {
				return e, true, fmt.Errorf("bad irreversible %q", v)
			}
			e.Irreversible = v
		case "signal":
			e.Signal = v
		case "target":
			e.Target = v
		case "internal":
			if v != "true" {
				return e, true, fmt.Errorf("bad internal %q (only internal=true is written)", v)
			}
			e.Internal = true
		case "qa":
			if v != "true" {
				return e, true, fmt.Errorf("bad qa %q (only qa=true is written)", v)
			}
			e.NeedsQA = true
		default:
			return e, true, fmt.Errorf("unknown key %s", k)
		}
	}
	for _, k := range []string{"event", "to", "fn", "attempt", "rework"} {
		if !seen[k] {
			return e, true, fmt.Errorf("missing %s", k)
		}
	}
	if !isState(e.To) || (e.From != "" && !isState(e.From)) {
		return e, true, fmt.Errorf("unknown state in from=%q to=%q", e.From, e.To)
	}
	if !contains(Functions, e.Fn) {
		return e, true, fmt.Errorf("unknown fn %q", e.Fn)
	}
	if e.Type == Attempt {
		_, rest, _ := strings.Cut(strings.TrimSpace(body), "\n")
		line, _, _ := strings.Cut(strings.TrimSpace(rest), "\n")
		r, found := strings.CutPrefix(strings.TrimSpace(line), resultPrefix)
		if !found || !contains(Results, strings.TrimSpace(r)) {
			return e, true, fmt.Errorf("an attempt note needs a \"%spass|fail\" line after the marker", resultPrefix)
		}
		e.Result = strings.TrimSpace(r)
	}
	_, rest, _ := strings.Cut(strings.TrimSpace(body), "\n")
	if e.Type == Attempt {
		_, rest, _ = strings.Cut(strings.TrimSpace(rest), "\n")
	}
	e.Text = strings.TrimSpace(rest)
	return e, true, nil
}

// EventType derives the core schema event_type of a transition.
func EventType(from, to string) string {
	switch {
	case from == "":
		return "start"
	case to == Blocked:
		return "block"
	case from == Blocked:
		return "unblock"
	case to == Cancelled:
		return "cancellation"
	case to == Executing && (from == Evaluating || from == InternalAcceptance):
		return "rejection"
	case from == InternalAcceptance && to == Delivery:
		return "internal_acceptance"
	case from == Verdict:
		return "verdict"
	case to == Closure:
		return "end"
	}
	return "state_change"
}

// Task is the replayed state of one task.
type Task struct {
	State         string // "" when there is no note yet
	BeforeBlocked string // the state to return to when unblocked
	Attempt       int
	HP            int
	Events        []Event // transitions only
	// Evaluations are the evaluator's attempt notes. Result is the latest one
	// since the task last entered evaluating, "" when there is none.
	Evaluations []Event
	Result      string
	Invalid     []string // notes with the marker that were not used, and why
	// Releases are the release events, in time order.
	Releases []Event
	// Previous is the task this one replaced after a client rejection.
	Previous string
	// Internal is true when the specialist marked the task internal as it
	// entered ready: it has no client verdict.
	Internal bool
	// NeedsQA is true when the specialist marked, as the task entered ready,
	// that its criteria are checked in QA.
	NeedsQA bool
	// Remarks are notes for people that keep the state (event=remark), e.g.
	// a correction after closure, in time order.
	Remarks []Event
}

// Replay applies the notes in time order. A note that does not follow the
// rules is listed in Invalid and does not change the state.
func Replay(events []Event) Task {
	sorted := append([]Event(nil), events...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].At.Before(sorted[j].At) })
	var t Task
	for _, e := range sorted {
		if e.Type == Attempt {
			if err := t.checkAttempt(e); err != nil {
				t.Invalid = append(t.Invalid, fmt.Sprintf("note %s (%s): %v", e.NoteID, e.At.Format(time.RFC3339), err))
				continue
			}
			t.Evaluations = append(t.Evaluations, e)
			t.Result = e.Result
			continue
		}
		if e.Type == Remark {
			if err := t.checkRemark(e); err != nil {
				t.Invalid = append(t.Invalid, fmt.Sprintf("note %s (%s): %v", e.NoteID, e.At.Format(time.RFC3339), err))
				continue
			}
			t.Remarks = append(t.Remarks, e)
			continue
		}
		if contains(Releases, e.Type) {
			if err := t.checkRelease(e); err != nil {
				t.Invalid = append(t.Invalid, fmt.Sprintf("note %s (%s): %v", e.NoteID, e.At.Format(time.RFC3339), err))
				continue
			}
			t.Releases = append(t.Releases, e)
			continue
		}
		if err := t.check(e); err != nil {
			t.Invalid = append(t.Invalid, fmt.Sprintf("note %s (%s): %v", e.NoteID, e.At.Format(time.RFC3339), err))
			continue
		}
		t.apply(e)
	}
	return t
}

func (t *Task) check(e Event) error {
	if e.Fn == "specialist" && e.AuthorKind != "human" {
		return fmt.Errorf("fn=specialist needs a note written by a person, not by %s", orUnknown(e.AuthorKind))
	}
	if e.From != t.State {
		return fmt.Errorf("from=%s but the task is in %q", e.From, t.State)
	}
	if !legacy(e) {
		if err := t.allowed(e.To, e.Internal); err != nil {
			return err
		}
	}
	if want := EventType(e.From, e.To); e.Type != want {
		return fmt.Errorf("event=%s, expected %s", e.Type, want)
	}
	if e.Previous != "" && e.Type != "start" {
		return fmt.Errorf("prev goes only on the first note of a task")
	}
	if err := checkMarks(e.Internal, e.NeedsQA, e.From, e.To, e.Fn, e.Reason); err != nil {
		return err
	}
	if e.From == Executing && e.To == Ready && e.Reason != Reassigned {
		return fmt.Errorf("executing -> ready is a reassignment: it needs reason=%s", Reassigned)
	}
	if want := t.nextAttempt(e.From, e.To); e.Attempt != want {
		return fmt.Errorf("attempt=%d, expected %d", e.Attempt, want)
	}
	return nil
}

func (t *Task) apply(e Event) {
	if e.To == Evaluating {
		t.Result = "" // a new evaluation starts
	}
	if e.To == Blocked {
		t.BeforeBlocked = t.State
	}
	t.State = e.To
	t.Attempt = e.Attempt
	if e.HP > 0 {
		t.HP = e.HP
	}
	if e.Previous != "" {
		t.Previous = e.Previous
	}
	if e.To == Ready && e.From != Executing { // a reassignment keeps the marks
		t.Internal = e.Internal
		t.NeedsQA = e.NeedsQA
	}
	if e.To == Closure && e.Internal { // marked internal late, at delivery
		t.Internal = true
	}
	t.Events = append(t.Events, e)
}

// legacy reports a note that older rules allowed and new notes cannot use.
// Old notes stay valid when read:
//   - evaluating -> internal_acceptance, written before awaiting_review existed;
//   - verdict -> executing, a client rejection reworked in the same task. Now
//     it closes the task and a new task references it (rule 24).
func legacy(e Event) bool {
	return (e.From == Evaluating && e.To == InternalAcceptance) ||
		(e.From == Verdict && e.To == Executing)
}

// allowed reports whether the task may move to the given state. internal is
// the internal mark of the move itself (delivery -> closure can set it).
func (t *Task) allowed(to string, internal bool) error {
	from := t.State
	switch {
	case from == Closure || from == Cancelled:
		return fmt.Errorf("the task is in %s and cannot change", from)
	case to == Cancelled:
		return nil
	case to == Blocked:
		if from == "" || from == Blocked {
			return fmt.Errorf("cannot block from %q", from)
		}
		return nil
	case from == Blocked:
		if to != t.BeforeBlocked {
			return fmt.Errorf("a blocked task returns to %s, not %s", t.BeforeBlocked, to)
		}
		return nil
	case from == Delivery && to == Verdict && t.Internal:
		return fmt.Errorf("an internal task has no client verdict: from delivery it goes to closure")
	case from == Delivery && to == Closure && !t.Internal && !internal:
		return fmt.Errorf("a client task gets the client's verdict first: move it to verdict. A task with no client goes to closure with --internal --reason <why> and a --note")
	case from == Evaluating && to == AwaitingReview && t.Result != "pass":
		return fmt.Errorf("a task waits for review only after a passing evaluation (hdf task verdict --result pass)")
	case contains(flow[from], to):
		return nil
	}
	return fmt.Errorf("%s -> %s is not a valid transition", stateName(from), to)
}

func (t *Task) nextAttempt(from, to string) int {
	a := t.Attempt
	if a == 0 {
		a = 1
	}
	if to == Executing && (from == Evaluating || from == InternalAcceptance || from == Verdict) {
		a++
	}
	return a
}

// Request is a transition someone asks for.
type Request struct {
	To       string
	Fn       string
	HP       int
	Drive    string
	Reason   string
	Evidence string
	// Previous is the task a client rejection replaced; only on a task's
	// first note.
	Previous string
	// Internal marks a task with no client, on the move to ready.
	Internal bool
	// NeedsQA marks a task whose criteria are checked in QA, on the move to
	// ready.
	NeedsQA bool
}

// checkMarks: internal=true and qa=true go on the specialist's note that
// enters ready from planning. A reassignment keeps the marks it had. A task
// found to have no client after the plan is marked internal on delivery ->
// closure, with a reason.
func checkMarks(internal, qa bool, from, to, fn, reason string) error {
	if !internal && !qa {
		return nil
	}
	if from == Delivery && to == Closure && !qa {
		if fn != "specialist" {
			return fmt.Errorf("only the specialist marks a task internal, not %s", fn)
		}
		if reason == "" {
			return fmt.Errorf("a task marked internal at delivery needs a reason: why it has no client verdict")
		}
		return nil
	}
	if to != Ready {
		return fmt.Errorf("internal and qa go on the note that enters ready (they are planned); internal can also go on delivery -> closure, with a reason")
	}
	if fn != "specialist" {
		return fmt.Errorf("only the specialist marks a task internal or needing QA, not %s", fn)
	}
	if from == Executing {
		return fmt.Errorf("a reassignment keeps the task's marks: it cannot set internal or qa")
	}
	return nil
}

// Next validates a request against the task and builds the event to write.
// requireHP enforces "no execution without HP".
func (t *Task) Next(r Request, requireHP bool) (Event, error) {
	if !isState(r.To) {
		return Event{}, fmt.Errorf("unknown state %q; states: %s", r.To, strings.Join(States, ", "))
	}
	if !contains(Functions, r.Fn) {
		return Event{}, fmt.Errorf("unknown function %q; functions: %s", r.Fn, strings.Join(Functions, ", "))
	}
	if err := t.allowed(r.To, r.Internal); err != nil {
		return Event{}, err
	}
	if !contains(writers[r.To], r.Fn) {
		return Event{}, fmt.Errorf("%s cannot move a task to %s (allowed: %s)", r.Fn, r.To, strings.Join(writers[r.To], ", "))
	}
	hp := r.HP
	if hp < 0 {
		return Event{}, fmt.Errorf("hp must be positive")
	}
	if hp > 0 && t.HP > 0 && hp != t.HP && !(r.Reason == "scope_change" && r.Fn == "specialist") {
		return Event{}, fmt.Errorf("HP are frozen at %d: a new value needs --reason scope_change, written by the specialist", t.HP)
	}
	if hp > 0 && r.Drive == "" && hp != t.HP {
		return Event{}, fmt.Errorf("HP come from DRIVE: give the ratings with --drive D3,R2,I2,V4,E3")
	}
	if r.Drive != "" && !driveRE.MatchString(r.Drive) {
		return Event{}, fmt.Errorf("drive must look like D3,R2,I2,V4,E3 (ratings 1-5)")
	}
	known := t.HP
	if hp > 0 {
		known = hp
	}
	if r.To == Ready && known == 0 {
		return Event{}, fmt.Errorf("a task is ready only with HP: give --hp and --drive")
	}
	if requireHP && r.To == Executing && known == 0 {
		return Event{}, fmt.Errorf("no HP for this task: define them (DRIVE) before execution")
	}
	if (r.To == Blocked || r.To == Cancelled || EventType(t.State, r.To) == "rejection") && r.Reason == "" {
		return Event{}, fmt.Errorf("moving to %s needs --reason", r.To)
	}
	if r.Previous != "" && t.State != "" {
		return Event{}, fmt.Errorf("--prev goes only on the first note of a task")
	}
	if err := checkMarks(r.Internal, r.NeedsQA, t.State, r.To, r.Fn, r.Reason); err != nil {
		return Event{}, err
	}
	if t.State == Executing && r.To == Ready && r.Reason != Reassigned {
		return Event{}, fmt.Errorf("executing -> ready reassigns the task (the person who executed it is away): give --reason %s", Reassigned)
	}
	if hp == t.HP {
		hp = 0 // only record HP when they are set or change
	}
	e := Event{
		Type:     EventType(t.State, r.To),
		From:     t.State,
		To:       r.To,
		Fn:       r.Fn,
		Attempt:  t.nextAttempt(t.State, r.To),
		HP:       hp,
		Drive:    r.Drive,
		Reason:   r.Reason,
		Evidence: r.Evidence,
		Previous: r.Previous,
		Internal: r.Internal,
		NeedsQA:  r.NeedsQA,
	}
	e.Rework = e.Type == "rejection"
	return e, nil
}

var driveRE = regexp.MustCompile(`^D[1-5],R[1-5],I[1-5],V[1-5],E[1-5]$`)

// Interval is one visit to a state.
type Interval struct {
	State   string
	Attempt int
	Start   time.Time
	End     time.Time // zero while the task is still in the state
}

// Intervals derives <state>_started_at / <state>_finished_at for each visit.
func (t *Task) Intervals() []Interval {
	var out []Interval
	for i, e := range t.Events {
		iv := Interval{State: e.To, Attempt: e.Attempt, Start: e.At}
		if i+1 < len(t.Events) {
			iv.End = t.Events[i+1].At
		}
		out = append(out, iv)
	}
	return out
}

func isState(s string) bool { return contains(States, s) }

func stateName(s string) string {
	if s == "" {
		return "(no state)"
	}
	return s
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func orUnknown(s string) string {
	if s == "" {
		return "an unknown author"
	}
	return "a " + s
}

// Verdict builds the evaluator's attempt note: the result of its evaluation,
// without a state change. After a pass the evaluator moves the task to
// awaiting_review (task.Service.Verdict); after a fail it stays in evaluating.
func (t *Task) Verdict(result, evidence string) (Event, error) {
	e := Event{Type: Attempt, From: t.State, To: t.State, Fn: "evaluator", Attempt: t.Attempt, Evidence: evidence, Result: result}
	if evidence == "" {
		return Event{}, fmt.Errorf("a verdict needs --evidence (the PR or the CI run checked)")
	}
	if err := t.checkAttempt(e); err != nil {
		return Event{}, err
	}
	return e, nil
}

func (t *Task) checkAttempt(e Event) error {
	if e.Fn != "evaluator" {
		return fmt.Errorf("only the evaluator writes an attempt note, not %s", e.Fn)
	}
	if t.State != Evaluating || e.From != Evaluating || e.To != Evaluating {
		return fmt.Errorf("a verdict is recorded in evaluating; the task is in %s", stateName(t.State))
	}
	if e.Attempt != t.Attempt {
		return fmt.Errorf("attempt=%d, expected %d", e.Attempt, t.Attempt)
	}
	if !contains(Results, e.Result) {
		return fmt.Errorf("result must be one of %s", strings.Join(Results, ", "))
	}
	return nil
}

// Remark builds a note for people that keeps the state: a correction or an
// addition, also after closure. It needs text.
func (t *Task) Remark(fn, text string) (Event, error) {
	if !contains(Functions, fn) {
		return Event{}, fmt.Errorf("unknown function %q; functions: %s", fn, strings.Join(Functions, ", "))
	}
	if strings.TrimSpace(text) == "" {
		return Event{}, fmt.Errorf("a remark needs text: --note")
	}
	a := t.Attempt
	if a == 0 {
		a = 1
	}
	e := Event{Type: Remark, From: t.State, To: t.State, Fn: fn, Attempt: a, Text: text}
	if t.State == "" {
		return Event{}, fmt.Errorf("the task has no HDF state yet: a remark goes on a task with notes")
	}
	return e, nil
}

func (t *Task) checkRemark(e Event) error {
	if e.Fn == "specialist" && e.AuthorKind != "human" {
		return fmt.Errorf("fn=specialist needs a note written by a person, not by %s", orUnknown(e.AuthorKind))
	}
	if t.State == "" || e.From != t.State || e.To != t.State {
		return fmt.Errorf("a remark keeps the state (from and to = %s)", stateName(t.State))
	}
	if e.Text == "" {
		return fmt.Errorf("a remark has no text")
	}
	return nil
}

// Release builds a release note (approval, integration, deployment, ...): the
// specialist copies into the task the reference of the protected control or
// mechanism. It keeps the state. e carries the type and the fields.
func (t *Task) Release(e Event) (Event, error) {
	if !contains(Releases, e.Type) {
		return Event{}, fmt.Errorf("unknown release event %q; events: %s", e.Type, strings.Join(Releases, ", "))
	}
	e.From, e.To, e.Fn, e.Attempt = t.State, t.State, "specialist", t.Attempt
	c := e
	c.AuthorKind = "human" // the service checks the writer
	if err := t.checkRelease(c); err != nil {
		return Event{}, err
	}
	return e, nil
}

// Deployed reports whether a deployment note was recorded in the current
// attempt.
func (t *Task) Deployed() bool {
	for _, e := range t.Releases {
		if e.Type == "deployment" && e.Attempt == t.Attempt {
			return true
		}
	}
	return false
}

// checkRelease validates a release event against the task. The record of
// truth is the protected control or the mechanism; the note keeps its
// reference, written by a person.
func (t *Task) checkRelease(e Event) error {
	if e.Fn != "specialist" || e.AuthorKind != "human" {
		return fmt.Errorf("a %s note is written by a person as the specialist, not by %s as %s", e.Type, orUnknown(e.AuthorKind), e.Fn)
	}
	if t.State == "" || t.State == Cancelled || e.From != t.State || e.To != t.State {
		return fmt.Errorf("a %s note keeps the state (from and to = %s)", e.Type, stateName(t.State))
	}
	if e.Attempt != t.Attempt {
		return fmt.Errorf("attempt=%d, expected %d", e.Attempt, t.Attempt)
	}
	need := map[string][][2]string{
		"approval":             {{"content", e.Content}, {"approval", e.Approval}},
		"approval_invalidated": {{"content", e.Content}},
		"integration":          {{"content", e.Content}, {"evidence", e.Evidence}},
		"deployment":           {{"content", e.Content}, {"evidence", e.Evidence}},
		"rollback":             {{"signal", e.Signal}, {"target", e.Target}},
		"correction":           {{"evidence", e.Evidence}},
	}
	for _, kv := range need[e.Type] {
		if kv[1] == "" {
			return fmt.Errorf("a %s note needs %s", e.Type, kv[0])
		}
	}
	if e.Type != "approval" && (e.Approver != "" || e.Irreversible != "") {
		return fmt.Errorf("approver and irreversible go only on an approval note")
	}
	return nil
}
