package watch

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/Avanxo-Technology/hdf/cli/internal/notes"
)

// Task groups in the Tasks view, in this order.
const (
	groupAgents   = iota // an agent works on it or holds it: executing, evaluating, planning at work
	groupPerson          // it waits for a person: the specialist or the client
	groupPlanning        // in planning, no agent at work
	groupOutside         // no HDF note: only the tracker status says where it is
)

var groupName = []string{"Agents at work", "Waiting for a person", "In planning", "Outside HDF · no HDF notes, tracker status only"}

// Group is who the task waits for, as the Tasks view groups it.
func Group(t Task, a Activity, now time.Time) int {
	switch {
	case Outside(t):
		return groupOutside
	case t.State == notes.Executing, t.State == notes.Evaluating && t.Result != "pass":
		return groupAgents // after a fail the generator reworks it
	case t.State == notes.Planning && Working(a, now):
		return groupAgents
	case t.State == notes.Planning:
		return groupPlanning
	}
	return groupPerson
}

// holder is who has the task now, in words.
func holder(t Task) string {
	switch {
	case t.State == notes.Verdict:
		return "Client"
	case t.State == notes.Evaluating && t.Result == "fail":
		return "Generator"
	case t.State == notes.Evaluating && t.Result != "":
		return "Specialist"
	case owner(t.State) == "":
		return "—"
	}
	return fnTitle(owner(t.State))
}

// inStepText is the time in the current step; a task outside HDF has none.
func inStepText(t Task, d time.Duration) string {
	if Outside(t) {
		return "—"
	}
	return Dur(d)
}

// stepText names the step, with the block or the evaluator's result.
func stepText(t Task, th Theme) string {
	switch {
	case Outside(t):
		return th.Dim.Render("tracker: " + orDash(t.Status))
	case t.State == notes.Blocked:
		return th.Bad.Render("✖ blocked")
	case t.State == notes.Evaluating && t.Result != "":
		return th.Warn.Render("evaluated " + t.Result)
	case IsActive(t):
		return th.Active.Render(label(t.State, false))
	}
	return label(t.State, false)
}

// taskTable is the list of the Tasks view: one row per task under its group,
// with named columns; the title goes on the row, or under it when the row
// has no room for it.
func (m *Model) taskTable(w int) []string {
	th := m.th
	const (
		ticketW = 9
		stepW   = 16
		timeW   = 7
		hpW     = 5
		withW   = 11
	)
	flowW := len(Flow)
	fixed := 4 + ticketW + 1 + flowW + 2 + stepW + timeW + hpW + 2 + withW + 2
	titleW := w - fixed
	inline := titleW >= 16
	head := fmt.Sprintf("    %-*s %-*s  %-*s%*s%*s  %-*s", ticketW, "Task", flowW, "Flow", stepW, "Step", timeW, "In step", hpW, "HP", withW, "With")
	if inline {
		head += "  Title"
	}
	out := []string{th.Dim.Render(ansi.Truncate(head, w, ""))}
	cell := func(s string, n int) string {
		s = ansi.Truncate(s, n, "…")
		return s + strings.Repeat(" ", max(n-ansi.StringWidth(s), 0))
	}
	right := func(s string, n int) string {
		s = ansi.Truncate(s, n, "…")
		return strings.Repeat(" ", max(n-ansi.StringWidth(s), 0)) + s
	}
	group := -1
	for i, t := range m.tasks {
		a := m.act[t.Ticket]
		if g := Group(t, a, m.now); g != group {
			group = g
			n := 0
			for _, x := range m.tasks {
				if Group(x, m.act[x.Ticket], m.now) == g {
					n++
				}
			}
			if len(out) > 1 {
				out = append(out, "")
			}
			out = append(out, "  "+th.Title.Render(fmt.Sprintf("%s (%d)", groupName[g], n)))
		}
		sel := " "
		if i == m.sel {
			sel = th.Accent.Render("▸")
		}
		mark, st := "●", th.Title
		switch {
		case t.State == notes.Blocked:
			mark, st = "✖", th.Bad
		case Working(a, m.now):
			mark, st = Spin(m.frame, m.o.Anim), th.Active
		case IsActive(t):
			mark, st = "◉", th.Accent
		}
		hp := right(fmt.Sprint(t.HP), hpW)
		if t.HP == 0 {
			hp = th.Warn.Render(right("—", hpW))
		}
		d := inState(t, m.now)
		pipe := MiniPipeline(t, th)
		if Outside(t) {
			mark, st, pipe = " ", th.Dim, strings.Repeat(" ", flowW) // no HDF steps to draw
		}
		row := " " + sel + st.Render(mark) + " " + st.Render(cell(t.Ticket, ticketW)) + " " + pipe + "  " +
			cell(stepText(t, th), stepW) + th.Dim.Render(right(inStepText(t, d), timeW)) + hp + "  " + cell(holder(t), withW)
		if inline {
			title := t.Title
			if i != m.sel {
				title = th.Dim.Render(title)
			}
			out = append(out, ansi.Truncate(row+"  "+title, w, "…"))
			continue
		}
		out = append(out, ansi.Truncate(row, w, "…"))
		out = append(out, th.Dim.Render(ansi.Truncate("      "+t.Title, w, "…")))
	}
	return out
}

// nowText says what happens to the task right now.
func (m *Model) nowText(t Task, a Activity) string {
	th := m.th
	switch {
	case t.State == notes.Blocked:
		return th.Bad.Render("Blocked " + Dur(inState(t, m.now)) + ": " + orText(t.Reason, "no reason given"))
	case Working(a, m.now) && len(a.Running) > 0:
		fn := a.Fn
		if fn == "" {
			fn = "agent"
		}
		return th.Active.Render(Spin(m.frame, m.o.Anim)+" "+fnTitle(fn)+" working") + th.Dim.Render(" · ") +
			stepName(a.Running[0]) + th.Dim.Render(" for "+Dur(m.now.Sub(a.Running[0].At)))
	case Working(a, m.now):
		return th.Active.Render(Spin(m.frame, m.o.Anim)+" agent working") + th.Dim.Render(" · last call "+Dur(m.now.Sub(a.LastAt))+" ago")
	}
	if w := Waiting(t, a); w != "" {
		return th.Warn.Render(strings.ToUpper(w[:1]) + strings.ToLower(w[1:]))
	}
	return "With " + holder(t) + th.Dim.Render(" for "+Dur(inState(t, m.now)))
}

// selectedSections is the panel of the selected task, as sections for fit:
// its name and facts, where it is, now and next, then the time in each step
// and the agent's work on it.
func (m *Model) selectedSections(w int) []section {
	th := m.th
	t, a, ok := m.selected()
	if !ok {
		return nil
	}
	rule := th.Accent.Render("▌") + th.Title.Render(" Selected task ") + th.Dim.Render(strings.Repeat("─", max(w-18, 0)))
	if Outside(t) {
		return []section{{prio: 0, lines: []string{
			ansi.Truncate(" "+rule, w, ""),
			ansi.Truncate("  "+th.Title.Render(t.Ticket)+"  "+t.Title, w, "…"),
			"  " + StateText(t, th),
			"  " + th.Dim.Render("No HDF notes: this task has no steps or times to show."),
		}}}
	}
	var facts []string
	if t.HP > 0 {
		facts = append(facts, fmt.Sprintf("HP %d", t.HP))
	} else {
		facts = append(facts, th.Warn.Render("no HP yet"))
	}
	if t.Attempt > 0 {
		facts = append(facts, fmt.Sprintf("attempt %d", t.Attempt))
	}
	if t.Rejections > 0 {
		facts = append(facts, th.Warn.Render(fmt.Sprintf("sent back %d×", t.Rejections)))
	}
	if t.Evidence != "" {
		facts = append(facts, "evidence "+t.Evidence)
	}
	head := []string{
		ansi.Truncate(" "+rule, w, ""),
		ansi.Truncate("  "+th.Title.Render(t.Ticket)+"  "+t.Title, w, "…"),
		ansi.Truncate("  "+th.Dim.Render(strings.Join(facts, th.Dim.Render(" · "))), w, "…"),
		"",
		"  " + th.Title.Render("Where it is"),
	}
	head = append(head, strings.Split(Pipeline(t, m.pos[t.Ticket], m.frame, w-2, m.o.Anim, th), "\n")...)
	head = append(head,
		ansi.Truncate("  "+th.Dim.Render("Now   ")+m.nowText(t, a), w, "…"),
		ansi.Truncate("  "+th.Dim.Render("Next  ")+NextStep(t), w, "…"))
	if t.State != notes.Blocked && t.Rejections > 0 && t.Reason != "" {
		head = append(head, ansi.Truncate("  "+th.Warn.Render("⟲ Last sent back: "+t.Reason), w, "…"))
	}
	for _, warn := range t.Warnings {
		head = append(head, ansi.Truncate("  "+th.Warn.Render("! "+warn), w, "…"))
	}
	secs := []section{{prio: 0, lines: head}, sec(3, Bars(t, a, m.now, m.frame, w, m.o.Anim, th))}
	if a.LastAt.IsZero() {
		return append(secs, sec(2, "  "+th.Title.Render("Agent work on this task")+"\n  "+th.Dim.Render("None yet: "+NextStep(t)+".")))
	}
	panel := strings.Split(ActivityPanel(a, m.o.TZ, m.now, m.frame, w, m.o.Anim, th), "\n")
	cut := min(3, len(panel))
	secs = append(secs, section{prio: 2, lines: panel[:cut]})
	if tl := Timeline(a, m.now, m.frame, w, m.o.Anim, th); tl != "" {
		secs = append(secs, sec(5, tl))
	}
	return append(secs,
		sec(4, Mix(m.mix, w, th)),
		section{prio: 6, lines: panel[cut:]})
}

// tasksBody is the Tasks view: the table, and the selected task beside it
// on wide screens or under it.
func (m *Model) tasksBody(w, h int) []string {
	if w < wideW {
		return fit(append([]section{{prio: 0, lines: m.taskTable(w)}}, m.selectedSections(w)...), h)
	}
	lw := w * 11 / 20
	rw := w - lw - 3
	left := fit([]section{{prio: 0, lines: m.taskTable(lw)}}, h)
	right := fit(m.selectedSections(rw), h)
	n := max(len(left), len(right))
	out := make([]string, n)
	sep := m.th.Dim.Render(" │ ")
	for i := range out {
		l, r := "", ""
		if i < len(left) {
			l = ansi.Truncate(left[i], lw, "…")
		}
		if i < len(right) {
			r = ansi.Truncate(right[i], rw, "…")
		}
		out[i] = l + strings.Repeat(" ", max(lw-ansi.StringWidth(l), 0)) + sep + r
	}
	return out
}
