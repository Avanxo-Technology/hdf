package task

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
	"github.com/Avanxo-Technology/hdf/cli/internal/notes"
	"github.com/Avanxo-Technology/hdf/cli/tracker"
	"github.com/Avanxo-Technology/hdf/cli/tracker/trackertest"
)

var states = map[string]string{
	"backlog": "planned", "planning": "planned", "ready": "scheduled", "executing": "in_progress",
	"evaluating": "in_progress", "awaiting_review": "in_progress", "internal_acceptance": "in_progress", "delivery": "done", "verdict": "done",
	"closure": "done", "blocked": "blocked", "cancelled": "cancelled",
}

// transitions is a tracker that refuses some status changes.
var transitions = map[string][]string{
	"planned":     {"planned", "scheduled", "in_progress", "done", "blocked", "cancelled"},
	"scheduled":   {"planned", "scheduled", "in_progress", "done", "blocked", "cancelled"},
	"in_progress": {"planned", "scheduled", "in_progress", "done", "blocked", "cancelled"},
	"done":        {"planned", "in_progress", "done"},
	"blocked":     {"planned", "scheduled", "in_progress", "blocked", "cancelled"},
	"cancelled":   {"cancelled"},
}

func setup(t *testing.T) (*Service, *trackertest.Fake, *bytes.Buffer) {
	t.Helper()
	f := trackertest.NewFake(
		tracker.Task{ID: "121", Group: "12", Ticket: "ABC-15", Title: "Página de servicio", Status: "planned", Kind: "service_page", Units: 1},
		tracker.Task{ID: "9", Group: "12", Ticket: "ABC-1", Title: "Vieja", Status: "done", Kind: "service_page", Units: 1},
		tracker.Task{ID: "200", Ticket: "ABC-30", Title: "En backlog", Status: "planned"},
	)
	f.Desc.Transitions = transitions
	clock := time.Date(2026, 12, 8, 14, 0, 0, 0, time.UTC) // 09:00 in Bogota
	f.Now = func() time.Time { clock = clock.Add(30 * time.Minute); return clock }
	bog, err := time.LoadLocation("America/Bogota")
	if err != nil {
		t.Fatal(err)
	}
	out := &bytes.Buffer{}
	s := &Service{
		Tracker:  f,
		Profile:  config.Profile{ProjectID: "13", States: states, Timezone: bog, RequireHP: true, RequireTask: true},
		Out:      out,
		StateDir: t.TempDir(),
	}
	return s, f, out
}

func TestMoveFullFlow(t *testing.T) {
	s, f, out := setup(t)
	ctx := context.Background()
	steps := []struct {
		r      notes.Request
		status string
	}{
		{notes.Request{To: "planning", Fn: "specialist"}, "planned"},
		{notes.Request{To: "ready", Fn: "specialist", HP: 5, Drive: "D3,R2,I2,V4,E3"}, "scheduled"},
		{notes.Request{To: "executing", Fn: "generator"}, "in_progress"},
		{notes.Request{To: "evaluating", Fn: "evaluator", Evidence: "https://github.com/o/r/pull/1"}, "in_progress"},
		{notes.Request{To: "executing", Fn: "generator", Reason: "criteria_failed"}, "in_progress"},
		{notes.Request{To: "evaluating", Fn: "evaluator"}, "in_progress"},
		{notes.Request{To: "awaiting_review"}, "in_progress"}, // through the pass verdict
		{notes.Request{To: "internal_acceptance", Fn: "specialist"}, "in_progress"},
		{notes.Request{To: "delivery", Fn: "specialist"}, "done"},
		{notes.Request{To: "verdict", Fn: "specialist"}, "done"},
		{notes.Request{To: "closure", Fn: "specialist"}, "done"},
	}
	for _, st := range steps {
		if st.r.To == "awaiting_review" {
			if err := s.Verdict(ctx, "ABC-15", "pass", "https://github.com/o/r/pull/1", ""); err != nil {
				t.Fatalf("pass verdict: %v", err)
			}
			if l, _ := s.Load(ctx, "ABC-15"); l.State.State != "awaiting_review" {
				t.Fatalf("after a pass the task is in %s", l.State.State)
			}
			continue
		}
		if err := s.Move(ctx, "ABC-15", st.r, ""); err != nil {
			t.Fatalf("move to %s: %v", st.r.To, err)
		}
		if got := f.Status("121"); got != st.status {
			t.Fatalf("after %s tracker status = %s, want %s", st.r.To, got, st.status)
		}
	}
	l, err := s.Load(ctx, "ABC-15")
	if err != nil {
		t.Fatal(err)
	}
	if l.State.State != "closure" || l.State.HP != 5 || l.State.Attempt != 2 || len(l.Warnings) != 0 {
		t.Fatalf("final: %+v warnings=%v", l.State, l.Warnings)
	}

	out.Reset()
	if err := s.Show(ctx, "ABC-15"); err != nil {
		t.Fatal(err)
	}
	// First note at 14:30 UTC = 09:30 Bogota; planning lasted 30 minutes.
	if !strings.Contains(out.String(), "planning             1        2026-12-08 09:30  2026-12-08 10:00  30m0s") {
		t.Fatalf("show output:\n%s", out.String())
	}
}

func TestMoveRefusesWhatTheTrackerCannotDo(t *testing.T) {
	s, f, _ := setup(t)
	ctx := context.Background()
	for _, r := range []notes.Request{
		{To: "planning", Fn: "specialist"},
		{To: "ready", Fn: "specialist", HP: 3, Drive: "D2,R2,I2,V2,E2"},
		{To: "executing", Fn: "generator"},
		{To: "evaluating", Fn: "evaluator"},
		{To: "awaiting_review"},
		{To: "internal_acceptance", Fn: "specialist"},
		{To: "delivery", Fn: "specialist"},
	} {
		if r.To == "awaiting_review" {
			if err := s.Verdict(ctx, "ABC-15", "pass", "https://github.com/o/r/pull/1", ""); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := s.Move(ctx, "ABC-15", r, ""); err != nil {
			t.Fatal(err)
		}
	}
	n := len(f.Log)
	err := s.Move(ctx, "ABC-15", notes.Request{To: "blocked", Fn: "specialist", Reason: "waiting_client"}, "")
	if err == nil || !strings.Contains(err.Error(), "Fake cannot go from done to blocked") {
		t.Fatalf("err = %v", err)
	}
	if len(f.Log) != n {
		t.Fatal("a refused move must not write a note")
	}
}

func TestMoveNeedsHPAndValidTransition(t *testing.T) {
	s, f, _ := setup(t)
	ctx := context.Background()
	if err := s.Move(ctx, "ABC-15", notes.Request{To: "executing", Fn: "generator"}, ""); err == nil {
		t.Fatal("executing from no state must fail")
	}
	if err := s.Move(ctx, "ABC-15", notes.Request{To: "planning", Fn: "specialist"}, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Move(ctx, "ABC-15", notes.Request{To: "ready", Fn: "specialist"}, ""); err == nil || !strings.Contains(err.Error(), "HP") {
		t.Fatalf("ready without HP: %v", err)
	}
	if len(f.Log) != 1 {
		t.Fatalf("notes = %d", len(f.Log))
	}
}

func TestTrackerErrorsStopTheCommand(t *testing.T) {
	s, f, _ := setup(t)
	f.Err = errors.New("tracker unreachable")
	if err := s.List(context.Background()); err == nil || !strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("list: %v", err)
	}
	if err := s.Move(context.Background(), "ABC-15", notes.Request{To: "planning", Fn: "specialist"}, ""); err == nil {
		t.Fatal("move must fail")
	}
}

func TestUseCurrentClear(t *testing.T) {
	s, _, out := setup(t)
	if _, err := s.Current(); !errors.Is(err, ErrNoCurrent) {
		t.Fatalf("current before use: %v", err)
	}
	if err := s.Use(context.Background(), "ABC-15"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "has no HP") {
		t.Fatalf("use must warn about HP:\n%s", out.String())
	}
	if cur, err := s.Current(); err != nil || cur != "ABC-15" {
		t.Fatalf("current = %q, %v", cur, err)
	}
	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Current(); !errors.Is(err, ErrNoCurrent) {
		t.Fatalf("current after clear: %v", err)
	}
}

func TestListAndWarnings(t *testing.T) {
	s, f, out := setup(t)
	ctx := context.Background()
	if err := s.Move(ctx, "ABC-15", notes.Request{To: "planning", Fn: "specialist"}, ""); err != nil {
		t.Fatal(err)
	}
	// A public note with the marker and a broken note: both ignored, both reported.
	f.AddRaw(tracker.Note{ID: "90", TaskID: "121", Body: "hdf:v1 event=state_change from=planning to=ready fn=specialist attempt=1 rework=false hp=3 drive=D1,R1,I1,V1,E1", CreatedAt: "2026-12-09T10:00:00Z", AuthorKind: tracker.Human})
	f.AddRaw(tracker.Note{ID: "91", TaskID: "121", Body: "hdf:v1 event=oops", CreatedAt: "2026-12-09T11:00:00Z", Internal: true, AuthorKind: tracker.Human})
	f.AddRaw(tracker.Note{ID: "92", TaskID: "121", Body: "Comentario de una persona", CreatedAt: "2026-12-09T12:00:00Z", Internal: true, AuthorKind: tracker.Human})
	out.Reset()
	if err := s.List(ctx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "ABC-15") || strings.Contains(out.String(), "ABC-1 ") {
		t.Fatalf("list:\n%s", out.String())
	}
	n, err := s.Check(ctx, "ABC-15")
	if err != nil || n != 2 {
		t.Fatalf("check: n=%d err=%v\n%s", n, err, out.String())
	}
}

func TestMoveRefusesSpecialistWithBotToken(t *testing.T) {
	s, f, _ := setup(t)
	f.Me.Kind = tracker.Bot
	err := s.Move(context.Background(), "ABC-15", notes.Request{To: "planning", Fn: "specialist"}, "")
	if err == nil || !strings.Contains(err.Error(), "only a person") {
		t.Fatalf("err = %v", err)
	}
	if len(f.Log) != 0 || f.Status("121") != "planned" {
		t.Fatal("no note and no status change may happen")
	}
}

// TestPlanCountsClosedTasksOfLivePlans: closed tasks count only in plans
// that still have an open task.
func TestPlanCountsClosedTasksOfLivePlans(t *testing.T) {
	s, f, _ := setup(t)
	ctx := context.Background()
	f.Items = append(f.Items, tracker.Task{ID: "300", Group: "77", Ticket: "ABC-40", Title: "Closed in an old plan", Status: "planned"})
	f.Items = append(f.Items, tracker.Task{ID: "122", Group: "12", Ticket: "ABC-16", Title: "Still open", Status: "planned"})
	close := func(ref string) {
		for _, r := range []notes.Request{
			{To: "planning", Fn: "specialist"}, {To: "ready", Fn: "specialist", HP: 3, Drive: "D1,R1,I1,V1,E1"},
			{To: "executing", Fn: "generator"}, {To: "evaluating", Fn: "evaluator"},
			{To: "internal_acceptance", Fn: "specialist"}, {To: "delivery", Fn: "specialist"},
			{To: "verdict", Fn: "specialist"}, {To: "closure", Fn: "specialist"},
		} {
			if r.To == "internal_acceptance" {
				// A pass moves the task to awaiting_review.
				if err := s.Verdict(ctx, ref, "pass", "https://github.com/o/r/pull/1", ""); err != nil {
					t.Fatalf("%s verdict: %v", ref, err)
				}
			}
			if err := s.Move(ctx, ref, r, ""); err != nil {
				t.Fatalf("%s to %s: %v", ref, r.To, err)
			}
		}
	}
	close("ABC-15")
	close("ABC-40")
	open, closed, err := s.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var o, c []string
	for _, l := range open {
		o = append(o, l.Task.Ticket)
	}
	for _, l := range closed {
		c = append(c, l.Task.Ticket+":"+l.State.State)
	}
	if strings.Join(o, ",") != "ABC-30,ABC-16" || strings.Join(c, ",") != "ABC-15:closure" {
		t.Fatalf("open %v closed %v", o, c)
	}
}

func TestShowDescriptionAndBlockReason(t *testing.T) {
	s, _, out := setup(t)
	f := trackertest.NewFake(tracker.Task{ID: "121", Ticket: "ABC-15", Title: "Página de servicio", Status: "planned",
		Description: "  Página de servicio de mantenimiento.\nCriterio: carga en menos de 2 s.  \n"})
	f.Desc.Transitions = transitions
	s.Tracker = f
	ctx := context.Background()
	for _, r := range []notes.Request{
		{To: "planning", Fn: "specialist"},
		{To: "ready", Fn: "specialist", HP: 3, Drive: "D2,R2,I2,V2,E2"},
		{To: "executing", Fn: "generator"},
		{To: "blocked", Fn: "generator", Reason: "missing_access"},
	} {
		if err := s.Move(ctx, "ABC-15", r, ""); err != nil {
			t.Fatalf("move to %s: %v", r.To, err)
		}
	}
	out.Reset()
	if err := s.Show(ctx, "ABC-15"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Blocked (reason: missing_access); returns to executing when unblocked.",
		"\nDescription (",
		"):\nPágina de servicio de mantenimiento.\nCriterio: carga en menos de 2 s.\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in:\n%s", want, out.String())
		}
	}
}

func TestShowEvaluation(t *testing.T) {
	// The generator reads hdf task show to know whether it reworks a task.
	s, _, out := setup(t)
	f := trackertest.NewFake(tracker.Task{ID: "121", Ticket: "ABC-15", Title: "Página", Status: "planned"})
	f.Desc.Transitions = transitions
	s.Tracker = f
	ctx := context.Background()
	for _, r := range []notes.Request{
		{To: "planning", Fn: "specialist"},
		{To: "ready", Fn: "specialist", HP: 3, Drive: "D2,R2,I2,V2,E2"},
		{To: "executing", Fn: "generator"},
		{To: "evaluating", Fn: "evaluator", Evidence: "https://github.com/o/r/pull/7"},
	} {
		if err := s.Move(ctx, "ABC-15", r, ""); err != nil {
			t.Fatalf("move to %s: %v", r.To, err)
		}
	}
	out.Reset()
	if err := s.Show(ctx, "ABC-15"); err != nil || strings.Contains(out.String(), "Evaluation:") {
		t.Fatalf("no verdict yet: %v\n%s", err, out)
	}
	if err := s.Verdict(ctx, "ABC-15", "fail", "https://github.com/o/r/pull/7", ""); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := s.Show(ctx, "ABC-15"); err != nil || !strings.Contains(out.String(), "Evaluation: fail (attempt 1, evidence https://github.com/o/r/pull/7, ") {
		t.Fatalf("verdict: %v\n%s", err, out)
	}
}

func TestNotesAndInternalTask(t *testing.T) {
	s, _, out := setup(t)
	f := trackertest.NewFake(tracker.Task{ID: "121", Ticket: "ABC-15", Title: "Página", Status: "planned"})
	f.Desc.Transitions = transitions
	s.Tracker = f
	ctx := context.Background()
	for _, m := range []struct {
		r    notes.Request
		text string
	}{
		{notes.Request{To: "planning", Fn: "specialist"}, ""},
		{notes.Request{To: "ready", Fn: "specialist", HP: 3, Drive: "D2,R3,I2,V2,E2", Internal: true}, "R3 by rule 22: two ratings differ."},
		{notes.Request{To: "executing", Fn: "generator"}, ""},
		{notes.Request{To: "evaluating", Fn: "evaluator", Evidence: "https://github.com/o/r/pull/7"}, ""},
	} {
		if err := s.Move(ctx, "ABC-15", m.r, m.text); err != nil {
			t.Fatalf("move to %s: %v", m.r.To, err)
		}
	}
	if err := s.Verdict(ctx, "ABC-15", "fail", "https://github.com/o/r/pull/7", "Criterion 1 fails: two rows for /contacto."); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := s.Show(ctx, "ABC-15"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Internal task: no client verdict", "Evaluation: fail (attempt 1", "\n  Criterion 1 fails: two rows for /contacto.\n"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("show lacks %q:\n%s", want, out)
		}
	}
	out.Reset()
	if err := s.Notes(ctx, "ABC-15"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"state_change planning -> ready  fn=specialist attempt=1 hp=3 drive=D2,R3,I2,V2,E2 internal",
		"\n  R3 by rule 22: two ratings differ.\n",
		"attempt fail  fn=evaluator attempt=1 evidence=https://github.com/o/r/pull/7",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("notes lacks %q:\n%s", want, out)
		}
	}
}

func TestRemarkAndNeedsQA(t *testing.T) {
	s, _, out := setup(t)
	f := trackertest.NewFake(tracker.Task{ID: "121", Ticket: "ABC-15", Title: "Página", Status: "planned"})
	f.Desc.Transitions = transitions
	s.Tracker = f
	ctx := context.Background()
	if err := s.Remark(ctx, "ABC-15", "specialist", "too early"); err == nil {
		t.Fatal("a remark needs a task with HDF notes")
	}
	for _, r := range []notes.Request{
		{To: "planning", Fn: "specialist"},
		{To: "ready", Fn: "specialist", HP: 3, Drive: "D2,R3,I2,V2,E2", NeedsQA: true},
	} {
		if err := s.Move(ctx, "ABC-15", r, ""); err != nil {
			t.Fatalf("move to %s: %v", r.To, err)
		}
	}
	if err := s.Remark(ctx, "ABC-15", "specialist", "The QA purge is done by the specialist."); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := s.Show(ctx, "ABC-15"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"HDF state: ready", "Needs QA:", "Remark (specialist,", "  The QA purge is done by the specialist."} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("show lacks %q:\n%s", want, out)
		}
	}
	out.Reset()
	if err := s.Notes(ctx, "ABC-15"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "remark") || !strings.Contains(out.String(), "The QA purge is done by the specialist.") {
		t.Fatalf("notes:\n%s", out)
	}
}

// toAcceptance moves ABC-15 to internal_acceptance through a pass.
func toAcceptance(t *testing.T, s *Service) {
	t.Helper()
	ctx := context.Background()
	for _, r := range []notes.Request{
		{To: "planning", Fn: "specialist"},
		{To: "ready", Fn: "specialist", HP: 3, Drive: "D2,R3,I2,V2,E2"},
		{To: "executing", Fn: "generator"},
		{To: "evaluating", Fn: "evaluator", Evidence: "https://github.com/o/r/pull/1"},
	} {
		if err := s.Move(ctx, "ABC-15", r, ""); err != nil {
			t.Fatalf("move to %s: %v", r.To, err)
		}
	}
	if err := s.Verdict(ctx, "ABC-15", "pass", "https://github.com/o/r/pull/1", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Move(ctx, "ABC-15", notes.Request{To: "internal_acceptance", Fn: "specialist"}, ""); err != nil {
		t.Fatal(err)
	}
}

func TestDeliveryNeedsDeployment(t *testing.T) {
	ctx := context.Background()
	s, f, out := setup(t)
	s.Profile.DeliveryNeedsDeployment = true
	f.Items[0].Description = "Change the title.\n\n## Release steps\n1. Merge the release PR.\n2. Purge the cache.\n\n## Criteria\n- title"
	toAcceptance(t, s)
	err := s.Move(ctx, "ABC-15", notes.Request{To: "delivery", Fn: "specialist"}, "")
	for _, want := range []string{"attempt 1 has no deployment note", "Release steps of the plan:", "  2. Purge the cache.", "hdf task release --event deployment", "--reason no_release ABC-15 delivery"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("lacks %q: %v", want, err)
		}
	}
	if err != nil && strings.Contains(err.Error(), "- title") {
		t.Fatalf("the criteria are not release steps: %v", err)
	}
	if err := s.Release(ctx, "ABC-15", notes.Event{Type: "deployment", Content: "3f2a9c1"}, ""); err == nil {
		t.Fatal("a deployment needs evidence")
	}
	if err := s.Release(ctx, "ABC-15", notes.Event{Type: "deployment", Content: "3f2a9c1", Evidence: "https://example.test/deploys/7"}, "Purge done."); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "ABC-15: deployment recorded (state internal_acceptance, attempt 1).") {
		t.Fatalf("out:\n%s", out)
	}
	if err := s.Move(ctx, "ABC-15", notes.Request{To: "delivery", Fn: "specialist"}, ""); err != nil {
		t.Fatalf("delivery after the deployment: %v", err)
	}
	out.Reset()
	if err := s.Show(ctx, "ABC-15"); err != nil || !strings.Contains(out.String(), "Release: deployment") {
		t.Fatalf("show: %v\n%s", err, out)
	}

	s2, f2, _ := setup(t)
	s2.Profile.DeliveryNeedsDeployment = true
	toAcceptance(t, s2)
	if err := s2.Move(ctx, "ABC-15", notes.Request{To: "delivery", Fn: "specialist", Reason: notes.NoRelease}, ""); err != nil {
		t.Fatalf("nothing to deploy: %v", err)
	}
	f2.Me.Kind = tracker.Bot
	if err := s2.Release(ctx, "ABC-15", notes.Event{Type: "deployment", Content: "3f2a9c1", Evidence: "https://example.test/d/1"}, ""); err == nil || !strings.Contains(err.Error(), "only a person") {
		t.Fatalf("a bot token writes no release note: %v", err)
	}

	s3, _, _ := setup(t)
	toAcceptance(t, s3)
	if err := s3.Move(ctx, "ABC-15", notes.Request{To: "delivery", Fn: "specialist"}, ""); err != nil {
		t.Fatalf("without workflow.delivery_needs_deployment delivery needs no deployment: %v", err)
	}
	if err := s3.Move(ctx, "ABC-15", notes.Request{To: "closure", Fn: "specialist", Internal: true, Reason: "no_client"}, ""); err == nil || !strings.Contains(err.Error(), "--note") {
		t.Fatalf("a late internal mark needs a note: %v", err)
	}
	if err := s3.Move(ctx, "ABC-15", notes.Request{To: "closure", Fn: "specialist", Internal: true, Reason: "no_client"}, "Internal tool."); err != nil {
		t.Fatal(err)
	}
	if l, _ := s3.Load(ctx, "ABC-15"); l.State.State != "closure" || !l.State.Internal {
		t.Fatalf("closed as internal: %+v", l.State)
	}
}
