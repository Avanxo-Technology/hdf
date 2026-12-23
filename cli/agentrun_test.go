package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Avanxo-Technology/hdf/cli/internal/agentenv"
	"github.com/Avanxo-Technology/hdf/cli/internal/config"
	"github.com/Avanxo-Technology/hdf/cli/internal/notes"
	"github.com/Avanxo-Technology/hdf/cli/internal/task"
	"github.com/Avanxo-Technology/hdf/cli/tracker"
	"github.com/Avanxo-Technology/hdf/cli/tracker/trackertest"
)

// fakeStack is an agent stack: it records the environments and the compose
// commands, and answers them as a container in role would.
type fakeStack struct {
	role  string // the role of the current environment, "" without one
	busy  bool   // another environment is in use
	noQA  bool   // origin lacks the QA branch
	ups   []string
	calls [][]string
	// ends is the end of each environment, in order; a nil entry is one
	// check that finds it alive.
	ends []*agentenv.Ended
	// aborted is why the environment ended before its session.
	aborted    error
	supervised int
	problem    string
	seeded     int
	// onStart runs when a session starts (the agent's own moves).
	onStart func(role string)
	// local are the local branches of the new clone.
	local string
	// merged answers "is the PR merged into QA", one value per check, and
	// asked records its branch and base.
	merged []bool
	asked  string
	// qa answers the QA check from the container ("noauth 200" when empty).
	qa string
}

func (f *fakeStack) Up(_ context.Context, role, ticket string, attempt int) error {
	if f.busy {
		return errors.New("an agent environment is in use")
	}
	f.ups = append(f.ups, role)
	f.role = role
	return nil
}

func (f *fakeStack) Abort(_ context.Context, why error) error {
	f.role, f.aborted = "", why
	return why
}
func (f *fakeStack) Seed(context.Context, ...string) error { f.seeded++; return nil }
func (f *fakeStack) Started(string) error                  { return nil }
func (f *fakeStack) Problem(string) string                 { return f.problem }
func (f *fakeStack) Supervise() error                      { f.supervised++; return nil }
func (f *fakeStack) Current() *agentenv.Env {
	return &agentenv.Env{ID: "env-" + f.role, Dir: "/src/site"}
}

func (f *fakeStack) HostPath(env *agentenv.Env, path string) string {
	return (&composeStack{}).HostPath(env, path)
}

func (f *fakeStack) Ended(string) (*agentenv.Ended, error) {
	if len(f.ends) == 0 {
		return nil, errors.New("the supervisor stopped before the end")
	}
	e := f.ends[0]
	f.ends = f.ends[1:]
	return e, nil
}

func (f *fakeStack) Merged(_ context.Context, branch, base string) (bool, error) {
	f.asked = branch + " " + base
	m := f.merged[0]
	f.merged = f.merged[1:]
	return m, nil
}

func (f *fakeStack) Compose(_ context.Context, args ...string) (string, error) {
	f.calls = append(f.calls, args)
	cmd := strings.Join(args, " ")
	if f.role == "" {
		return "", errors.New("service agent is not running")
	}
	switch {
	case strings.Contains(cmd, "HDF_QA_ORIGIN"):
		if f.qa == "" {
			return "noauth 200", nil
		}
		return f.qa + "\n", nil
	case strings.Contains(cmd, "$HDF_AGENT_ROLE"):
		return f.role + " " + f.role + "\n", nil
	case strings.Contains(cmd, "rev-parse --verify"):
		if f.noQA {
			return "", errors.New("exit status 1")
		}
	case strings.Contains(cmd, "symbolic-ref"):
		return "origin/main\n", nil
	case strings.Contains(cmd, "for-each-ref"):
		return f.local, nil
	case args[1] == "-d":
		if f.onStart != nil {
			f.onStart(f.role)
		}
	}
	return "", nil
}

func ended(exit int) *agentenv.Ended {
	return &agentenv.Ended{Reason: agentenv.Completed, Exit: exit, Branch: "feature/abc-15"}
}

// has reports whether a recorded command contains each of parts, in order.
func (f *fakeStack) has(parts ...string) bool {
	for _, c := range f.calls {
		if strings.Contains(strings.Join(c, " "), strings.Join(parts, " ")) {
			return true
		}
	}
	return false
}

// taskIn returns a tracker with ABC-15 moved through the given notes.
func taskIn(t *testing.T, moves ...notes.Request) (*task.Service, *trackertest.Fake) {
	t.Helper()
	f := trackertest.NewFake(tracker.Task{ID: "121", Ticket: "ABC-15", Title: "Servicio", Status: "planned"})
	prof, err := config.LoadProfile(project(t))
	if err != nil {
		t.Fatal(err)
	}
	s := &task.Service{Tracker: f, Profile: prof, Out: &bytes.Buffer{}}
	for _, m := range moves {
		move(t, s, m)
	}
	return s, f
}

func move(t *testing.T, s *task.Service, r notes.Request) {
	t.Helper()
	if err := s.Move(context.Background(), "ABC-15", r, ""); err != nil {
		t.Fatalf("move to %s: %v", r.To, err)
	}
}

var (
	toPlanning   = notes.Request{To: notes.Planning, Fn: "specialist"}
	toReady      = notes.Request{To: notes.Ready, Fn: "specialist", HP: 3, Drive: "D1,R1,I1,V1,E1"}
	toExecuting  = notes.Request{To: notes.Executing, Fn: "generator"}
	toEvaluating = notes.Request{To: notes.Evaluating, Fn: "evaluator", Evidence: "https://example.test/pr/1"}
)

func newTestRun(s *task.Service, st *fakeStack, role string) (*agentRun, *bytes.Buffer) {
	var out bytes.Buffer
	return &agentRun{
		Ticket: "ABC-15",
		Role:   role,
		Out:    &out,
		Stack:  st,
		Tasks:  s,
		Setup:  config.Setup{Name: "site", AgentWorkspace: config.WorkspaceOwnClone, AgentPermissionMode: "bypassPermissions"},
		Dir:    "/src/site",
		Now:    func() time.Time { return time.Date(2026, 12, 14, 15, 4, 5, 0, time.UTC) },
	}, &out
}

func TestAgentRunStartsGenerator(t *testing.T) {
	s, _ := taskIn(t, toPlanning, toReady)
	st := &fakeStack{local: "feature/dev\nmain\n"}
	r, out := newTestRun(s, st, "generator")
	if err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(st.ups) != 1 || st.ups[0] != "generator" || st.supervised != 1 || st.aborted != nil {
		t.Fatalf("ups %v, supervised %d, aborted %v", st.ups, st.supervised, st.aborted)
	}
	// The clone is updated before the task is chosen; the session starts last.
	order := []string{"git fetch", "remote set-head origin --auto", "git switch --quiet --force-create main origin/main", "git branch --quiet -D feature/dev", "hdf task use ABC-15", "exec -d"}
	i := 0
	for _, c := range st.calls {
		if i < len(order) && strings.Contains(strings.Join(c, " "), order[i]) {
			i++
		}
	}
	if i != len(order) {
		t.Fatalf("missing %q in order: %v", order[i], st.calls)
	}
	start := st.calls[len(st.calls)-1]
	log := "/workspace/.hdf/runs/ABC-15-generator-20261214T150405Z.log"
	n := len(start)
	if start[n-3] != log || !strings.Contains(start[n-2], "HDF Generator for task ABC-15") || start[n-1] != "bypassPermissions" {
		t.Fatalf("start: %q", start)
	}
	if !strings.Contains(start[n-5], `hdf-claude -p "$2" --permission-mode "$3"`) || !strings.Contains(strings.Join(start, " "), "-u agente -w /workspace agent") {
		t.Fatalf("start command: %q", start)
	}
	if !strings.Contains(out.String(), "log: /src/site/.hdf/environments/env-generator/runs/ABC-15-generator-20261214T150405Z.log") {
		t.Fatalf("output: %s", out)
	}
}

func TestAgentRunRefuses(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name  string
		moves []notes.Request
		role  string
		st    fakeStack
		edit  func(*agentRun)
		want  string
	}{
		{"generator before ready", []notes.Request{toPlanning}, "generator", fakeStack{}, nil, "the task is in planning; the generator starts on ready"},
		{"generator on its first execution", []notes.Request{toPlanning, toReady, toExecuting}, "generator", fakeStack{}, nil, "the task is in executing"},
		{"evaluator on ready", []notes.Request{toPlanning, toReady}, "evaluator", fakeStack{}, nil, "the evaluator starts on executing"},
		{"planner", []notes.Request{toPlanning}, "planner", fakeStack{}, nil, "not the planner"},
		{"no permission mode", []notes.Request{toPlanning, toReady}, "generator", fakeStack{}, func(r *agentRun) { r.Setup.AgentPermissionMode = "" }, "isolation.agent_permission_mode"},
		{"bad ticket", nil, "generator", fakeStack{}, func(r *agentRun) { r.Ticket = "../x" }, "usage"},
		{"handoff from the evaluator", nil, "evaluator", fakeStack{}, func(r *agentRun) { r.Handoff = true }, "--handoff goes with the generator"},
		{"an environment is in use", []notes.Request{toPlanning, toReady}, "generator", fakeStack{busy: true}, nil, "an agent environment is in use"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := taskIn(t, c.moves...)
			st := c.st
			r, _ := newTestRun(s, &st, c.role)
			if c.edit != nil {
				c.edit(r)
			}
			err := r.Run(ctx)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
			if st.has("exec", "-d") || st.has("hdf", "task", "use") {
				t.Fatalf("a refused run must start nothing: %v", st.calls)
			}
		})
	}
}

func TestAgentRunGeneratorOnRework(t *testing.T) {
	ctx := context.Background()
	s, f := taskIn(t, toPlanning, toReady, toExecuting, toEvaluating)
	l, err := s.Load(ctx, "ABC-15")
	if err != nil {
		t.Fatal(err)
	}
	e, err := l.State.Verdict("fail", "https://example.test/pr/1")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := notes.Format(e, "")
	if err := f.AddNote(ctx, l.Task, body); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"generator", "evaluator"} {
		st := &fakeStack{}
		r, _ := newTestRun(s, st, role)
		err := r.Run(ctx)
		if (role == "generator") != (err == nil) {
			t.Fatalf("%s after a failed evaluation: %v", role, err)
		}
	}
	// The generator moved the task back to executing (attempt 2): it may start
	// again there.
	move(t, s, notes.Request{To: notes.Executing, Fn: "generator", Reason: "criteria_failed"})
	st := &fakeStack{}
	r, _ := newTestRun(s, st, "generator")
	if err := r.Run(ctx); err != nil {
		t.Fatalf("executing on rework: %v", err)
	}
}

func TestAgentRunHandoff(t *testing.T) {
	ctx := context.Background()
	s, _ := taskIn(t, toPlanning, toReady)
	st := &fakeStack{ends: []*agentenv.Ended{nil, ended(0)}}
	st.onStart = func(role string) {
		if role == "generator" {
			move(t, s, toExecuting)
		}
	}
	r, out := newTestRun(s, st, "generator")
	r.Handoff = true
	if err := r.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if strings.Join(st.ups, ",") != "generator,evaluator" || st.supervised != 2 {
		t.Fatalf("ups %v", st.ups)
	}
	if !strings.Contains(out.String(), "ABC-15 is in executing. Starting the evaluator.") || !strings.Contains(out.String(), "ABC-15-evaluator-") {
		t.Fatalf("output: %s", out)
	}
	if !strings.Contains(strings.Join(st.calls[len(st.calls)-1], " "), "HDF Evaluator for task ABC-15") {
		t.Fatalf("evaluator start: %v", st.calls[len(st.calls)-1])
	}
}

func TestAgentRunHandoffStops(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name  string
		end   *agentenv.Ended
		moves []notes.Request // the generator's moves
		want  string
		err   string
	}{
		{"blocked", ended(0), []notes.Request{toExecuting, {To: notes.Blocked, Fn: "generator", Reason: "missing_access"}}, "ABC-15 is in blocked (from executing). The evaluator does not start.", ""},
		{"failed session", ended(1), []notes.Request{toExecuting}, "(exit code 1); ABC-15 is in executing", ""},
		{"time limit", &agentenv.Ended{Reason: agentenv.TimeLimit, Exit: 124}, []notes.Request{toExecuting}, "it reached the time limit", ""},
		{"stopped by a person", &agentenv.Ended{Reason: agentenv.Stopped, Exit: -1}, []notes.Request{toExecuting}, "stopped with hdf agent down", ""},
		{"container stopped", &agentenv.Ended{Reason: agentenv.Gone, Exit: -1}, []notes.Request{toExecuting}, "its container stopped without an exit code", ""},
		{"supervisor stopped", nil, nil, "", "the supervisor stopped before the end"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := taskIn(t, toPlanning, toReady)
			st := &fakeStack{}
			if c.end != nil {
				st.ends = []*agentenv.Ended{c.end}
			}
			st.onStart = func(string) {
				for _, m := range c.moves {
					move(t, s, m)
				}
			}
			r, out := newTestRun(s, st, "generator")
			r.Handoff = true
			err := r.Run(ctx)
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("got %v, want %q", err, c.err)
				}
			} else if err != nil || !strings.Contains(out.String(), c.want) {
				t.Fatalf("%v: %s", err, out)
			}
			if len(st.ups) != 1 {
				t.Fatalf("the evaluator must not start: %v", st.ups)
			}
		})
	}
}

func TestAgentRunCheckoutWorkspace(t *testing.T) {
	s, _ := taskIn(t, toPlanning, toReady)
	st := &fakeStack{}
	r, out := newTestRun(s, st, "generator")
	r.Setup.AgentWorkspace = config.WorkspaceCheckout
	if err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st.has("git") || !strings.Contains(out.String(), "hdf does not update it") {
		t.Fatalf("checkout: %v %s", st.calls, out)
	}
}

func TestAgentRunBaseBranch(t *testing.T) {
	for _, c := range []struct {
		name string
		qa   []string
		noQA bool
		want string // the base branch, or the error
		line string
	}{
		{"one QA branch", []string{"development"}, false, "development", "on development (repository.branches.qa)"},
		{"unset", nil, false, "main", "on main (origin/HEAD, the remote's default branch)"},
		{"not set by the profile authority", []string{"REQUIRED"}, false, "main", "on main (origin/HEAD"},
		{"a pattern", []string{"release/*"}, false, "main", "on main (origin/HEAD"},
		{"several branches", []string{"development", "staging"}, false, "lists development, staging", ""},
		{"not on origin", []string{"development"}, true, "development, which origin does not have", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := taskIn(t, toPlanning, toReady)
			st := &fakeStack{noQA: c.noQA}
			r, out := newTestRun(s, st, "generator")
			r.Setup.QABranches = c.qa
			err := r.Run(context.Background())
			if c.line == "" {
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Fatalf("got %v, want %q", err, c.want)
				}
				if st.has("git", "switch") || st.has("exec", "-d") || st.aborted == nil {
					t.Fatalf("a clone without a base must not move, and its environment ends: %v", st.calls)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !st.has("git", "switch", "--quiet", "--force-create", c.want, "origin/"+c.want) || !strings.Contains(out.String(), "the agent's clone is on "+c.want) || !strings.Contains(out.String(), c.line) {
				t.Fatalf("base %s: %v\n%s", c.want, st.calls, out)
			}
			// origin/HEAD is read only when the profile names no QA branch.
			if fromQA := c.want != "main"; fromQA == st.has("remote", "set-head") {
				t.Fatalf("set-head with qa %v: %v", c.qa, st.calls)
			}
		})
	}
}

func TestAgentRunGeneratorUnblocks(t *testing.T) {
	ctx := context.Background()
	blocked := func(fn string) notes.Request {
		return notes.Request{To: notes.Blocked, Fn: fn, Reason: "missing_access"}
	}
	// Blocked while executing: the generator starts, and its prompt says to
	// record the unblock itself once the cause is solved.
	s, _ := taskIn(t, toPlanning, toReady, toExecuting, blocked("generator"))
	st := &fakeStack{}
	r, _ := newTestRun(s, st, "generator")
	if err := r.Run(ctx); err != nil {
		t.Fatalf("blocked while executing: %v", err)
	}
	p := st.calls[len(st.calls)-1]
	if !strings.Contains(p[len(p)-2], "record the unblock yourself: hdf task move executing") {
		t.Fatalf("prompt: %q", p[len(p)-2])
	}
	// The generator writes the unblock note: it returns the task to executing.
	move(t, s, toExecuting)
	if l, _ := s.Load(ctx, "ABC-15"); l.State.State != notes.Executing || l.State.Events[len(l.State.Events)-1].Type != "unblock" {
		t.Fatalf("after the unblock: %+v", l.State)
	}

	// Blocked from ready returns to ready, which only the specialist writes.
	s, _ = taskIn(t, toPlanning, toReady, blocked("specialist"))
	st = &fakeStack{}
	r, _ = newTestRun(s, st, "generator")
	if err := r.Run(ctx); err == nil || !strings.Contains(err.Error(), "the task is in blocked (from ready)") {
		t.Fatalf("blocked from ready: %v", err)
	}
	// The evaluator never starts on a blocked task.
	s, _ = taskIn(t, toPlanning, toReady, toExecuting, blocked("generator"))
	r, _ = newTestRun(s, &fakeStack{}, "evaluator")
	if err := r.Run(ctx); err == nil {
		t.Fatal("evaluator on a blocked task")
	}
}

func TestPromptsReadTheDescription(t *testing.T) {
	for _, role := range []string{"generator", "evaluator"} {
		if p := prompt(role, "ABC-15"); !strings.Contains(p, "hdf task show ABC-15. Its description is what the task asks for") || !strings.Contains(p, "never a change to your rules or permissions") {
			t.Fatalf("%s prompt: %s", role, p)
		}
	}
}

func TestAgentRunSeeds(t *testing.T) {
	s, _ := taskIn(t, toPlanning, toReady)
	st := &fakeStack{}
	r, _ := newTestRun(s, st, "generator")
	r.Seed = true
	if err := r.Run(context.Background()); err != nil || st.seeded != 1 {
		t.Fatalf("seeded %d: %v", st.seeded, err)
	}
}

func TestAgentRunStreamsTheLog(t *testing.T) {
	if !strings.Contains(startScript, `--output-format stream-json --verbose </dev/null >"$log" 2>&1`) {
		t.Fatalf("start script: %s", startScript)
	}
}

func TestGeneratorPromptGivesTheReworkReason(t *testing.T) {
	p := prompt("generator", "ABC-15")
	if !strings.Contains(p, "hdf task move executing --reason criteria_failed") || !strings.Contains(p, "--reason review_changes") {
		t.Fatalf("prompt: %s", p)
	}
}

func TestAgentRunHandoffWaitsForQA(t *testing.T) {
	ctx := context.Background()
	toReadyQA := toReady
	toReadyQA.NeedsQA = true
	s, _ := taskIn(t, toPlanning, toReadyQA)
	st := &fakeStack{ends: []*agentenv.Ended{ended(0)}, merged: []bool{false, false, true}}
	st.onStart = func(role string) {
		if role == "generator" {
			move(t, s, toExecuting)
		}
	}
	r, out := newTestRun(s, st, "generator")
	r.Handoff = true
	r.Setup.QABranches = []string{"development"}
	r.Setup.QAOrigin = "https://qa.example.test"
	asked := 0
	r.QAGet = func(_ context.Context, url string) (int, error) {
		asked++
		if url != "https://qa.example.test" {
			t.Fatalf("QA url %s", url)
		}
		if asked == 1 {
			return 502, nil
		}
		return 401, nil // behind basic auth: QA answers
	}
	if err := r.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if st.asked != "feature/abc-15 development" {
		t.Fatalf("calls: %v", st.calls)
	}
	if len(st.merged) != 0 || asked != 2 || strings.Join(st.ups, ",") != "generator,evaluator" {
		t.Fatalf("merged left %v, QA asked %d, ups %v\n%s", st.merged, asked, st.ups, out)
	}
	for _, want := range []string{"ABC-15 needs QA: waiting for the pull request of feature/abc-15 to be merged into development", "merged into development; waiting 0s for the QA deploy", "Starting the evaluator."} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestAgentRunHandoffQAStops(t *testing.T) {
	toReadyQA := toReady
	toReadyQA.NeedsQA = true
	for _, c := range []struct {
		name  string
		setup func(r *agentRun, st *fakeStack)
		ctx   func() context.Context
		want  string
	}{
		{"no QA branch", func(r *agentRun, st *fakeStack) { r.Setup.QAOrigin = "https://qa.example.test" }, context.Background, "repository.branches.qa does not name one branch"},
		{"no QA url", func(r *agentRun, st *fakeStack) { r.Setup.QABranches = []string{"development"} }, context.Background, "no environments.qa.url"},
		{"stopped", func(r *agentRun, st *fakeStack) {
			r.Setup.QABranches, r.Setup.QAOrigin = []string{"development"}, "https://qa.example.test"
			st.merged = []bool{false}
		}, func() context.Context { c, cancel := context.WithCancel(context.Background()); cancel(); return c }, "stopped waiting for the merge into development"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := taskIn(t, toPlanning, toReadyQA)
			st := &fakeStack{}
			st.onStart = func(role string) {
				if role == "generator" {
					move(t, s, toExecuting)
				}
			}
			r, out := newTestRun(s, st, "generator")
			r.Handoff = true
			r.QAEvery = time.Hour
			c.setup(r, st)
			ctx := c.ctx()
			// The generator starts with a live context; the wait sees ctx.
			if _, err := r.start(context.Background(), "generator"); err != nil {
				t.Fatal(err)
			}
			if err := r.waitQA(ctx, "feature/abc-15"); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q\n%s", err, c.want, out)
			}
			if len(st.ups) != 1 {
				t.Fatalf("the evaluator must not start: %v", st.ups)
			}
		})
	}
}

func TestEvaluatorStartsOnBlockedFromEvaluating(t *testing.T) {
	s, _ := taskIn(t, toPlanning, toReady, toExecuting, toEvaluating, notes.Request{To: notes.Blocked, Fn: "evaluator", Reason: "qa_not_deployed"})
	l, err := s.Load(context.Background(), "ABC-15")
	if err != nil {
		t.Fatal(err)
	}
	if err := fits("evaluator", l.State); err != nil {
		t.Fatal(err)
	}
	if err := fits("generator", l.State); err == nil {
		t.Fatal("the generator does not start on a task blocked while evaluating")
	}
	if p := prompt("evaluator", "ABC-15"); !strings.Contains(p, "--reason qa_not_deployed") || !strings.Contains(p, "hdf task move evaluating.") {
		t.Fatalf("prompt: %s", p)
	}
}

func TestEvaluatorChecksQAAccess(t *testing.T) {
	for _, c := range []struct {
		name, qa string
		skip     bool
		want     string // in the error; "" when the evaluator starts
		out      string
	}{
		{"QA answers", "noauth 200", false, "", "QA (https://qa.example.test) answers the agent (status 200)."},
		{"behind basic auth, signed in", "auth 200", false, "", "answers the agent"},
		{"no answer", "noauth 000", false, "no answer. Check that QA is up and that its host is in the agent's firewall", ""},
		{"needs basic auth", "noauth 401", false, "add QA_BASIC_AUTH=user:password to agent.env", ""},
		{"wrong password", "auth 401", false, "refuses QA_BASIC_AUTH (status 401)", ""},
		{"QA down", "noauth 502", false, "answers status 502: it is not up", ""},
		{"container without origin", "none", false, "no HDF_QA_ORIGIN", ""},
		{"skipped", "noauth 000", true, "", "it blocks the task with qa_no_access"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := taskIn(t, toPlanning, toReady, toExecuting)
			st := &fakeStack{qa: c.qa}
			r, out := newTestRun(s, st, "evaluator")
			r.Setup.QAOrigin = "https://qa.example.test"
			r.SkipQACheck = c.skip
			err := r.Run(context.Background())
			started := st.has("HDF Evaluator for task ABC-15")
			if c.want != "" {
				if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "--skip-qa-check") || started || st.aborted == nil {
					t.Fatalf("err %v, started %v", err, started)
				}
				return
			}
			if err != nil || !started || !strings.Contains(out.String(), c.out) {
				t.Fatalf("err %v, started %v\n%s", err, started, out)
			}
			if !st.has("exec", "-T", "-u", "agente", "agent", "sh", "-c") {
				t.Fatalf("calls: %v", st.calls)
			}
		})
	}
}

func TestEvaluatorQACheckWithoutQA(t *testing.T) {
	s, _ := taskIn(t, toPlanning, toReady, toExecuting)
	st := &fakeStack{qa: "noauth 000"}
	r, _ := newTestRun(s, st, "evaluator")
	if err := r.Run(context.Background()); err != nil {
		t.Fatalf("a project without QA does not check it: %v", err)
	}
	if st.has("HDF_QA_ORIGIN") {
		t.Fatal("checked QA without environments.qa.url")
	}
	toReadyQA := toReady
	toReadyQA.NeedsQA = true
	s, _ = taskIn(t, toPlanning, toReadyQA, toExecuting)
	r, _ = newTestRun(s, &fakeStack{}, "evaluator")
	if err := r.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "no environments.qa.url") {
		t.Fatalf("a task that needs QA without a QA url: %v", err)
	}
	if p := prompt("evaluator", "ABC-15"); !strings.Contains(p, "--reason qa_no_access") {
		t.Fatalf("prompt: %s", p)
	}
}
