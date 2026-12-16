// Package task implements `hdf task`: the HDF state machine of tracker tasks,
// kept in internal notes through the tracker's adapter.
package task

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
	"github.com/Avanxo-Technology/hdf/cli/internal/notes"
	"github.com/Avanxo-Technology/hdf/cli/tracker"
)

// Service runs task commands for one project.
type Service struct {
	Tracker tracker.Tracker
	Profile config.Profile
	Out     io.Writer
	// StateDir keeps the current task of this machine or container.
	StateDir string
}

// Loaded is a tracker task with its replayed notes.
type Loaded struct {
	Task     tracker.Task
	State    notes.Task
	Warnings []string
}

// Load reads one task and replays its notes.
func (s *Service) Load(ctx context.Context, ref string) (Loaded, error) {
	t, err := s.Tracker.Find(ctx, ref)
	if err != nil {
		return Loaded{}, err
	}
	cs, err := s.Tracker.Notes(ctx, []tracker.Task{t})
	if err != nil {
		return Loaded{Task: t}, err
	}
	l := Loaded{Task: t}
	l.State, l.Warnings = replay(cs, t.ID)
	return l, nil
}

func replay(cs []tracker.Note, taskID string) (notes.Task, []string) {
	var evs []notes.Event
	var warn []string
	for _, c := range cs {
		if c.TaskID != taskID {
			continue
		}
		e, ok, err := notes.Parse(c.Body)
		if !ok {
			continue
		}
		if err != nil {
			warn = append(warn, fmt.Sprintf("note %s does not parse: %v", c.ID, err))
			continue
		}
		if !c.Internal {
			warn = append(warn, fmt.Sprintf("note %s is visible outside the team and is ignored: telemetry notes must be internal", c.ID))
			continue
		}
		at, err := parseTime(c.CreatedAt)
		if err != nil {
			warn = append(warn, fmt.Sprintf("note %s has no readable date: %v", c.ID, err))
			continue
		}
		e.NoteID, e.Author, e.AuthorKind, e.At = c.ID, c.Author, c.AuthorKind, at
		evs = append(evs, e)
	}
	t := notes.Replay(evs)
	return t, append(warn, t.Invalid...)
}

func parseTime(s string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unknown date format %q", s)
}

// all loads every task of the project with its replayed notes (one read of
// the notes for all the tasks; the adapter batches it as its tracker allows).
func (s *Service) all(ctx context.Context) ([]Loaded, error) {
	tasks, err := s.Tracker.Tasks(ctx)
	if err != nil {
		return nil, err
	}
	cs, err := s.Tracker.Notes(ctx, tasks)
	if err != nil {
		return nil, err
	}
	byTask := map[string][]tracker.Note{}
	for _, c := range cs {
		byTask[c.TaskID] = append(byTask[c.TaskID], c)
	}
	out := make([]Loaded, 0, len(tasks))
	for _, t := range tasks {
		l := Loaded{Task: t}
		l.State, l.Warnings = replay(byTask[t.ID], t.ID)
		out = append(out, l)
	}
	return out, nil
}

// isOpen reports whether a task is open in HDF terms. The tracker statuses
// of a cancelled and a closed task come from the profile (workflow.states).
func (s *Service) isOpen(l Loaded) bool {
	state := l.State.State
	if s.trackerCancelled(l) || state == notes.Closure || state == notes.Cancelled {
		return false
	}
	// Finished in the tracker before telemetry existed.
	return !(l.Task.Status == s.Profile.States[notes.Closure] && state == "")
}

func (s *Service) trackerCancelled(l Loaded) bool {
	c, ok := s.Profile.States[notes.Cancelled]
	return ok && l.Task.Status == c
}

// trackerName names the tracker for people ("tracker" when it does not say).
func (s *Service) trackerName(ctx context.Context) string {
	if d, err := s.Tracker.Describe(ctx); err == nil && d.Name != "" {
		return d.Name
	}
	return "tracker"
}

// Open loads the project's tasks that are open in HDF terms, with their
// replayed notes (one comment read per plan).
func (s *Service) Open(ctx context.Context) ([]Loaded, error) {
	all, err := s.all(ctx)
	if err != nil {
		return nil, err
	}
	var out []Loaded
	for _, l := range all {
		if s.isOpen(l) {
			out = append(out, l)
		}
	}
	return out, nil
}

// Plan loads the open tasks and the tasks closed in HDF terms that share a
// group (plan, cycle) with an open task: the groups still in progress. Same
// tracker calls as Open.
func (s *Service) Plan(ctx context.Context) (open, closed []Loaded, err error) {
	all, err := s.all(ctx)
	if err != nil {
		return nil, nil, err
	}
	live := map[string]bool{}
	for _, l := range all {
		if s.isOpen(l) {
			open = append(open, l)
			if l.Task.Group != "" {
				live[l.Task.Group] = true
			}
		}
	}
	for _, l := range all {
		if l.State.State == notes.Closure && l.Task.Group != "" && live[l.Task.Group] {
			closed = append(closed, l)
		}
	}
	return open, closed, nil
}

// List prints the tasks that are open in HDF terms.
func (s *Service) List(ctx context.Context) error {
	open, err := s.Open(ctx)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(s.Out, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "TICKET\t%s\tHDF STATE\tHP\tTYPE\tTITLE\n", strings.ToUpper(s.trackerName(ctx)))
	for _, l := range open {
		t := l.Task
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", t.Ticket, t.Status, orDash(l.State.State), hpText(l.State.HP), orDash(t.Kind), t.Title)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if len(open) == 0 {
		fmt.Fprintln(s.Out, "No open tasks.")
	}
	return nil
}

// Show prints one task's state, HP and the time spent in each state.
func (s *Service) Show(ctx context.Context, ref string) error {
	l, err := s.Load(ctx, ref)
	if err != nil {
		return err
	}
	tz := s.Profile.Timezone
	fmt.Fprintf(s.Out, "%s  %s\n", l.Task.Ticket, l.Task.Title)
	fmt.Fprintf(s.Out, "%s status: %s   HDF state: %s   HP: %s   attempt: %d", s.trackerName(ctx),
		l.Task.Status, orDash(l.State.State), hpText(l.State.HP), l.State.Attempt)
	if l.Task.Units > 0 || l.Task.Kind != "" {
		fmt.Fprintf(s.Out, "   units: %d (%s)", l.Task.Units, orDash(l.Task.Kind))
	}
	fmt.Fprintln(s.Out)
	if l.State.State == notes.Blocked {
		fmt.Fprintf(s.Out, "Blocked (reason: %s); returns to %s when unblocked.\n", orDash(blockReason(l.State)), l.State.BeforeBlocked)
	}
	if l.State.Internal {
		fmt.Fprintln(s.Out, "Internal task: no client verdict; from delivery it goes to closure.")
	}
	if l.State.NeedsQA {
		fmt.Fprintln(s.Out, "Needs QA: the criteria are checked in the QA environment, after the work is merged into the QA branch and deployed.")
	}
	if n := len(l.State.Evaluations); n > 0 && l.State.Result != "" {
		e := l.State.Evaluations[n-1]
		fmt.Fprintf(s.Out, "Evaluation: %s (attempt %d, evidence %s, %s by %s).\n",
			e.Result, e.Attempt, orDash(e.Evidence), e.At.In(s.Profile.Timezone).Format("2006-01-02 15:04"), orDash(e.Author))
		if e.Text != "" {
			fmt.Fprintln(s.Out, indent(e.Text))
		}
	}
	if d := strings.TrimSpace(l.Task.Description); d != "" {
		fmt.Fprintf(s.Out, "\nDescription (%s):\n%s\n", s.trackerName(ctx), d)
	}
	if l.State.Previous != "" {
		fmt.Fprintf(s.Out, "Replaces %s after a client rejection.\n", l.State.Previous)
	}
	for _, e := range l.State.Releases {
		fmt.Fprintf(s.Out, "Release: %s %s by %s\n", e.Type, e.At.In(tz).Format("2006-01-02 15:04"), e.Author)
	}
	for _, e := range l.State.Remarks {
		fmt.Fprintf(s.Out, "Remark (%s, %s by %s):\n%s\n", e.Fn, e.At.In(tz).Format("2006-01-02 15:04"), orDash(e.Author), indent(e.Text))
	}
	if len(l.State.Events) > 0 {
		fmt.Fprintf(s.Out, "\nTimes (%s):\n", tz)
		w := tabwriter.NewWriter(s.Out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "STATE\tATTEMPT\tSTARTED\tFINISHED\tDURATION\tBY")
		for i, iv := range l.State.Intervals() {
			end, dur := "-", "-"
			if !iv.End.IsZero() {
				end = iv.End.In(tz).Format("2006-01-02 15:04")
				dur = iv.End.Sub(iv.Start).Round(time.Minute).String()
			}
			fmt.Fprintf(w, "%s\t%d\t%s\t%s\t%s\t%s\n", iv.State, iv.Attempt, iv.Start.In(tz).Format("2006-01-02 15:04"), end, dur, l.State.Events[i].Author)
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}
	for _, w := range l.Warnings {
		fmt.Fprintln(s.Out, "warning:", w)
	}
	return nil
}

// blockReason is the reason of the note that last blocked the task.
func blockReason(t notes.Task) string {
	for i := len(t.Events) - 1; i >= 0; i-- {
		if t.Events[i].To == notes.Blocked {
			return t.Events[i].Reason
		}
	}
	return ""
}

// Move validates a transition, writes the internal note, then moves the
// tracker status when the HDF state maps to another one.
// Notes prints every HDF note of a task in time order: what each records
// (state, attempt, HP, DRIVE, reason, evidence, result) and its text, then
// the notes that do not count and why.
func (s *Service) Notes(ctx context.Context, ref string) error {
	t, err := s.Tracker.Find(ctx, ref)
	if err != nil {
		return err
	}
	cs, err := s.Tracker.Notes(ctx, []tracker.Task{t})
	if err != nil {
		return err
	}
	type row struct {
		at   time.Time
		head string
		text string
	}
	var rows []row
	for _, c := range cs {
		if c.TaskID != t.ID {
			continue
		}
		e, ok, perr := notes.Parse(c.Body)
		if !ok {
			continue
		}
		at, _ := parseTime(c.CreatedAt)
		if perr != nil {
			rows = append(rows, row{at, fmt.Sprintf("note %s by %s: does not parse (%v)", c.ID, orDash(c.Author), perr), ""})
			continue
		}
		rows = append(rows, row{at, noteHead(e, c, at, s.Profile.Timezone), e.Text})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].at.Before(rows[j].at) })
	fmt.Fprintf(s.Out, "%s  %s\n", t.Ticket, t.Title)
	if len(rows) == 0 {
		fmt.Fprintln(s.Out, "No HDF notes yet.")
	}
	for _, r := range rows {
		fmt.Fprintln(s.Out, r.head)
		if r.text != "" {
			fmt.Fprintln(s.Out, indent(r.text))
		}
	}
	_, warn := replay(cs, t.ID)
	for _, w := range warn {
		fmt.Fprintln(s.Out, "warning:", w)
	}
	return nil
}

func noteHead(e notes.Event, c tracker.Note, at time.Time, tz *time.Location) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s", at.In(tz).Format("2006-01-02 15:04"), e.Type)
	if e.Type == notes.Attempt {
		fmt.Fprintf(&b, " %s", e.Result)
	} else if e.From != "" {
		fmt.Fprintf(&b, " %s -> %s", e.From, e.To)
	} else {
		fmt.Fprintf(&b, " -> %s", e.To)
	}
	fmt.Fprintf(&b, "  fn=%s attempt=%d", e.Fn, e.Attempt)
	for _, kv := range [][2]string{{"hp", hpOrEmpty(e.HP)}, {"drive", e.Drive}, {"reason", e.Reason}, {"evidence", e.Evidence}, {"prev", e.Previous}} {
		if kv[1] != "" {
			fmt.Fprintf(&b, " %s=%s", kv[0], kv[1])
		}
	}
	if e.Internal {
		b.WriteString(" internal")
	}
	if !c.Internal {
		b.WriteString(" (visible outside the team: ignored)")
	}
	fmt.Fprintf(&b, "  by %s", orDash(c.Author))
	return b.String()
}

func hpOrEmpty(n int) string {
	if n <= 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// indent prints text for people under a note, two spaces in.
func indent(text string) string {
	return "  " + strings.ReplaceAll(strings.TrimSpace(text), "\n", "\n  ")
}

func (s *Service) Move(ctx context.Context, ref string, r notes.Request, text string) error {
	l, err := s.Load(ctx, ref)
	if err != nil {
		return err
	}
	return s.move(ctx, l, r, text)
}

// move writes the transition note for a loaded task and syncs the tracker
// status.
func (s *Service) move(ctx context.Context, l Loaded, r notes.Request, text string) error {
	e, err := l.State.Next(r, s.Profile.RequireHP)
	if err != nil {
		return fmt.Errorf("%s: %w", l.Task.Ticket, err)
	}
	if r.Internal && r.To == notes.Closure && strings.TrimSpace(text) == "" {
		return fmt.Errorf("%s: a task marked internal at delivery needs a --note that says why it has no client verdict", l.Task.Ticket)
	}
	if r.To == notes.Delivery && s.Profile.DeliveryNeedsDeployment && !l.State.Deployed() && r.Reason != notes.NoRelease {
		return fmt.Errorf("%s: %s", l.Task.Ticket, s.releaseMissing(l))
	}
	if r.Fn == "specialist" {
		id, err := s.Tracker.Whoami(ctx)
		if err != nil {
			return fmt.Errorf("%s: cannot check who writes the note: %w", l.Task.Ticket, err)
		}
		if id.Kind != tracker.Human {
			return fmt.Errorf("%s: only a person writes as specialist; this token belongs to a %s", l.Task.Ticket, id.Kind)
		}
	}
	target, ok := s.Profile.States[r.To]
	if !ok {
		return fmt.Errorf("profile: workflow.states has no tracker status for %s", r.To)
	}
	d, err := s.Tracker.Describe(ctx)
	if err != nil {
		return err
	}
	if !d.CanMove(l.Task.Status, target) {
		return fmt.Errorf("%s: %s cannot go from %s to %s, so %s is not possible now", l.Task.Ticket, d.Name, l.Task.Status, target, r.To)
	}
	body, err := notes.Format(e, text)
	if err != nil {
		return err
	}
	if err := s.Tracker.AddNote(ctx, l.Task, body); err != nil {
		return err
	}
	if target != l.Task.Status {
		if err := s.Tracker.SetStatus(ctx, l.Task, target, e.Reason); err != nil {
			return fmt.Errorf("%s: note written, but the %s status did not change (%s -> %s): %w", l.Task.Ticket, d.Name, l.Task.Status, target, err)
		}
	}
	fmt.Fprintf(s.Out, "%s: %s -> %s (%s, attempt %d). %s: %s.\n", l.Task.Ticket, orDash(e.From), e.To, e.Type, e.Attempt, d.Name, target)
	return nil
}

// releaseMissing says what a move to delivery needs when the profile asks for
// a deployment first, with the release steps of the plan when the
// description has them.
func (s *Service) releaseMissing(l Loaded) string {
	var b strings.Builder
	fmt.Fprintf(&b, "delivery means the work is in production (workflow.delivery_needs_deployment), and attempt %d has no deployment note.\n", l.State.Attempt)
	if steps := releaseSteps(l.Task.Description); steps != "" {
		fmt.Fprintf(&b, "Release steps of the plan:\n%s\n", indent(steps))
	}
	b.WriteString("When every step is done, record the deploy: hdf task release --event deployment --content <commit> --evidence <URL of the deploy or of the live check>\n")
	fmt.Fprintf(&b, "With nothing to deploy: hdf task move --fn specialist --reason %s %s delivery", notes.NoRelease, l.Task.Ticket)
	return b.String()
}

// releaseSteps returns the section of a task description whose heading
// starts with "Release" (hdf-plan writes it), without the heading.
func releaseSteps(desc string) string {
	var out []string
	in := false
	for _, line := range strings.Split(desc, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "#") {
			in = strings.HasPrefix(strings.ToLower(strings.TrimSpace(strings.TrimLeft(t, "#"))), "release")
			continue
		}
		if in {
			out = append(out, line)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// Release writes a release note that keeps the task's state: the
// specialist copies the reference of the protected control or mechanism
// (approval, integration, deployment, rollback, correction). Only a person
// writes it.
func (s *Service) Release(ctx context.Context, ref string, e notes.Event, text string) error {
	l, err := s.Load(ctx, ref)
	if err != nil {
		return err
	}
	e, err = l.State.Release(e)
	if err != nil {
		return fmt.Errorf("%s: %w", l.Task.Ticket, err)
	}
	id, err := s.Tracker.Whoami(ctx)
	if err != nil {
		return fmt.Errorf("%s: cannot check who writes the note: %w", l.Task.Ticket, err)
	}
	if id.Kind != tracker.Human {
		return fmt.Errorf("%s: only a person writes a release note; this token belongs to a %s", l.Task.Ticket, id.Kind)
	}
	body, err := notes.Format(e, text)
	if err != nil {
		return err
	}
	if err := s.Tracker.AddNote(ctx, l.Task, body); err != nil {
		return err
	}
	fmt.Fprintf(s.Out, "%s: %s recorded (state %s, attempt %d).\n", l.Task.Ticket, e.Type, e.To, e.Attempt)
	return nil
}

// Remark writes a note for people that keeps the task's state
// (event=remark): a correction or an addition, also after closure. hdf task
// show and hdf task notes print it.
func (s *Service) Remark(ctx context.Context, ref, fn, text string) error {
	l, err := s.Load(ctx, ref)
	if err != nil {
		return err
	}
	e, err := l.State.Remark(fn, text)
	if err != nil {
		return fmt.Errorf("%s: %w", l.Task.Ticket, err)
	}
	if fn == "specialist" {
		id, err := s.Tracker.Whoami(ctx)
		if err != nil {
			return fmt.Errorf("%s: cannot check who writes the note: %w", l.Task.Ticket, err)
		}
		if id.Kind != tracker.Human {
			return fmt.Errorf("%s: only a person writes as specialist; this token belongs to a %s", l.Task.Ticket, id.Kind)
		}
	}
	body, err := notes.Format(e, text)
	if err != nil {
		return err
	}
	if err := s.Tracker.AddNote(ctx, l.Task, body); err != nil {
		return err
	}
	fmt.Fprintf(s.Out, "%s: remark added (%s, state %s).\n", l.Task.Ticket, fn, e.To)
	return nil
}

func (s *Service) currentFile() string {
	return filepath.Join(s.StateDir, safeDir(s.Profile.ProjectID), "current")
}

// Use makes a task the current one, after showing it.
func (s *Service) Use(ctx context.Context, ref string) error {
	l, err := s.Load(ctx, ref)
	if err != nil {
		return err
	}
	if l.State.State == notes.Closure || l.State.State == notes.Cancelled || s.trackerCancelled(l) {
		return fmt.Errorf("%s is closed", l.Task.Ticket)
	}
	if err := os.MkdirAll(filepath.Dir(s.currentFile()), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(s.currentFile(), []byte(l.Task.Ticket+"\n"), 0o600); err != nil {
		return err
	}
	fmt.Fprintf(s.Out, "Current task: %s  %s\nHDF state: %s   HP: %s\n", l.Task.Ticket, l.Task.Title, orDash(l.State.State), hpText(l.State.HP))
	if l.State.HP == 0 && s.Profile.RequireHP {
		fmt.Fprintln(s.Out, "This task has no HP. Define them (DRIVE ratings and HP) before execution.")
	}
	return nil
}

// ErrNoCurrent means no task was chosen.
var ErrNoCurrent = errors.New("no current task: choose one with `hdf task use <ticket>`")

// Current returns the current ticket of this machine or container.
// PlainNote writes an internal note for people on a task, outside the HDF
// telemetry (no marker): e.g. a recorded exception.
func (s *Service) PlainNote(ctx context.Context, ref, text string) error {
	t, err := s.Tracker.Find(ctx, ref)
	if err != nil {
		return err
	}
	return s.Tracker.AddNote(ctx, t, text)
}

func (s *Service) Current() (string, error) {
	b, err := os.ReadFile(s.currentFile())
	if errors.Is(err, os.ErrNotExist) {
		return "", ErrNoCurrent
	}
	if err != nil {
		return "", err
	}
	t := strings.TrimSpace(string(b))
	if t == "" {
		return "", ErrNoCurrent
	}
	return t, nil
}

// Clear forgets the current task.
func (s *Service) Clear() error {
	err := os.Remove(s.currentFile())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Check reads a task's notes and reports problems (for audits).
func (s *Service) Check(ctx context.Context, ref string) (int, error) {
	l, err := s.Load(ctx, ref)
	if err != nil {
		return 0, err
	}
	sort.Strings(l.Warnings)
	for _, w := range l.Warnings {
		fmt.Fprintln(s.Out, w)
	}
	return len(l.Warnings), nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func hpText(hp int) string {
	if hp == 0 {
		return "-"
	}
	return fmt.Sprint(hp)
}

// Verdict writes the evaluator's result as an internal attempt note. The
// state and the tracker status do not change: the specialist moves the task.
func (s *Service) Verdict(ctx context.Context, ref, result, evidence, text string) error {
	l, err := s.Load(ctx, ref)
	if err != nil {
		return err
	}
	e, err := l.State.Verdict(result, evidence)
	if err != nil {
		return fmt.Errorf("%s: %w", l.Task.Ticket, err)
	}
	pass := e.Result == "pass"
	if _, ok := s.Profile.States[notes.AwaitingReview]; pass && !ok {
		return fmt.Errorf("profile: workflow.states has no tracker status for %s", notes.AwaitingReview)
	}
	body, err := notes.Format(e, text)
	if err != nil {
		return err
	}
	if err := s.Tracker.AddNote(ctx, l.Task, body); err != nil {
		return err
	}
	fmt.Fprintf(s.Out, "%s: evaluation %s recorded (attempt %d).\n", l.Task.Ticket, e.Result, e.Attempt)
	if !pass {
		fmt.Fprintf(s.Out, "%s: the task stays in %s; the generator reworks it.\n", l.Task.Ticket, e.To)
		return nil
	}
	// The attempt note is written; replay it locally instead of reading the
	// tracker again.
	l.State.Result = e.Result
	return s.move(ctx, l, notes.Request{To: notes.AwaitingReview, Fn: "evaluator", Evidence: evidence}, "Evaluation passed. Waiting for the specialist's review.")
}

// safeDir turns a project id into one folder name.
func safeDir(id string) string {
	id = strings.NewReplacer("/", "_", "\\", "_").Replace(id)
	if id == "" || id == "." || id == ".." {
		return "_" + id
	}
	return id
}
