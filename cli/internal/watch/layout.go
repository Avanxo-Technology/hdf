package watch

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Views, switched with tab, 1, 2 and 3.
const (
	viewTasks = iota
	viewBoard
	viewAgents
	viewCount
)

// Layout breakpoints. Below compactW columns or compactH rows (a small tmux
// pane) each task takes one line; from wideW columns the task and the agent
// sit side by side.
const (
	compactW = 60
	compactH = 16
	wideW    = 120
)

// section is a block of lines with a priority: when the screen is short, the
// blocks with the highest number are left out first.
type section struct {
	prio  int
	lines []string
}

func sec(prio int, s string) section {
	if s == "" {
		return section{prio: prio}
	}
	return section{prio: prio, lines: strings.Split(s, "\n")}
}

// fit keeps the sections, in their order, that fit in h lines, dropping the
// least important first; a blank line separates kept sections.
func fit(secs []section, h int) []string {
	keep := make([]bool, len(secs))
	for i, s := range secs {
		keep[i] = len(s.lines) > 0
	}
	size := func() int {
		n, first := 0, true
		for i, s := range secs {
			if keep[i] {
				if !first {
					n++
				}
				n += len(s.lines)
				first = false
			}
		}
		return n
	}
	for size() > h {
		worst := -1
		for i, s := range secs {
			if keep[i] && s.prio > 0 && (worst < 0 || s.prio >= secs[worst].prio) {
				worst = i
			}
		}
		if worst < 0 {
			break // only must-keep sections left: cut below
		}
		keep[worst] = false
	}
	var out []string
	for i, s := range secs {
		if !keep[i] {
			continue
		}
		if len(out) > 0 {
			out = append(out, "")
		}
		out = append(out, s.lines...)
	}
	if len(out) > h {
		out = out[:max(h, 0)]
	}
	return out
}

// View implements tea.Model.
func (m *Model) View() tea.View {
	v := tea.NewView(m.Render())
	v.AltScreen = true
	v.WindowTitle = "hdf watch · " + m.o.Project
	if m.o.Wall {
		v.WindowTitle = m.wallTitle()
	}
	return v
}

// Render draws the whole screen for the current size.
func (m *Model) Render() string {
	if m.o.Wall {
		return m.wallRender()
	}
	th := m.th
	w, h := max(m.width, 20), max(m.height, 6)
	compact := w < compactW || h < compactH

	var out []string
	out = append(out, m.header(w, compact))
	if !compact {
		out = append(out, th.Dim.Render(strings.Repeat("─", w)))
		if len(m.tasks)+len(m.closed) > 0 {
			out = append(out,
				PointsLine(CountPoints(m.tasks, m.closed), w, th),
				Crew(m.tasks, m.act, m.now, m.frame, w, m.o.Anim, th),
				th.Dim.Render(strings.Repeat("─", w)))
		}
	}
	footer := m.footer(w, compact)
	bodyH := h - len(out) - len(footer)

	var body []string
	switch {
	case m.loading && len(m.tasks) == 0:
		body = []string{"  " + th.Accent.Render(Spin(m.frame, m.o.Anim)) + " reading tasks…"}
	case len(m.tasks) == 0 && m.err == nil:
		body = []string{"  " + th.Dim.Render("No open tasks.")}
	case compact:
		body = m.compactBody(w, bodyH)
	case m.view == viewBoard:
		body = m.boardBody(w, bodyH)
	case m.view == viewAgents:
		body = m.agentsBody(w, bodyH)
	default:
		body = m.tasksBody(w, bodyH)
	}
	for len(body) < bodyH {
		body = append(body, "")
	}
	out = append(out, body...)
	out = append(out, footer...)
	for i, l := range out {
		out[i] = ansi.Truncate(l, w, "…")
	}
	return strings.Join(out, "\n")
}

func (m *Model) header(w int, compact bool) string {
	th := m.th
	clock := m.now.In(m.o.TZ).Format("15:04:05")
	if !compact && w >= 100 {
		clock = m.now.In(m.o.TZ).Format("02 Jan 15:04:05")
	}
	right := clock
	if g := Gauge(WIP(m.tasks, m.o.BlockedInWIP), m.o.WIPLimit, th); g != "" && w >= 70 {
		right = g + "   " + clock
	}
	if p := CountPoints(m.tasks, m.closed); compact && p.Total() > 0 && w >= 50 {
		right = fmt.Sprintf("%d/%d HP done   ", p.Done, p.Total()) + right
	}
	tabs := ""
	if !compact {
		names := []string{"1 Tasks", "2 Board", "3 Agents"}
		for i, n := range names {
			if i == m.view {
				tabs += " " + th.Active.Render("["+n+"]")
			} else {
				tabs += " " + th.Dim.Render(" "+n+" ")
			}
		}
	}
	left := th.Title.Render("hdf watch") + th.Dim.Render(" · "+m.o.Project)
	if m.o.Role != nil {
		if r := m.o.Role(); r != "" {
			left += th.Warn.Render(" · " + r)
		}
	}
	left += tabs
	return pad(left, right, w)
}

func (m *Model) footer(w int, compact bool) []string {
	th := m.th
	status := ""
	switch {
	case m.err != nil:
		status = th.Bad.Render("could not read tasks: " + m.err.Error())
	case !m.loadedAt.IsZero():
		ago := "read " + Dur(m.now.Sub(m.loadedAt)) + " ago"
		if m.now.Sub(m.loadedAt) < 2e9 {
			ago = "read just now"
		}
		status = th.Dim.Render(ago)
		if m.loading {
			status += " " + th.Accent.Render(Spin(m.frame, m.o.Anim))
		}
	}
	keys := "↑↓ task · tab view · r reload · a animation · q quit"
	if m.view == viewBoard && !compact {
		keys = "↑↓ task · ←→ step · tab view · r reload · a animation · q quit"
	}
	switch {
	case w < 50:
		keys = "↑↓ tab q"
	case w < 80:
		keys = "↑↓ · tab · r · a · q"
	}
	line := pad(ansi.Truncate(status, max(w-ansi.StringWidth(keys)-2, 0), "…"), th.Dim.Render(keys), w)
	if compact {
		return []string{line}
	}
	return []string{th.Dim.Render(strings.Repeat("─", w)), line}
}

// listLines draws every task on one line, active first, with group titles.
func (m *Model) listLines(w int, groups bool) []string {
	th := m.th
	var out []string
	group := -1
	for i, t := range m.tasks {
		g := 1
		if IsActive(t) {
			g = 0
		}
		if groups && g != group {
			group = g
			name := "Other tasks"
			if g == 0 {
				name = fmt.Sprintf("Active (%d)", m.activeCount())
			}
			out = append(out, th.Dim.Render("  "+name))
		}
		sel := " "
		if i == m.sel {
			sel = th.Accent.Render("▸")
		}
		mark, ticket := " ", fmt.Sprintf("%-8s", t.Ticket)
		if IsActive(t) {
			mark, ticket = th.Active.Render(m.activeMark(t)), th.Active.Render(ticket)
		}
		pipe := MiniPipeline(t, th)
		if Outside(t) {
			pipe = strings.Repeat(" ", len(Flow)) // no HDF steps to draw
		}
		line := fmt.Sprintf(" %s%s %s %s  %s", sel, mark, ticket, pipe, StateText(t, th))
		if sts := TimeInStates(t, m.now); len(sts) > 0 && sts[len(sts)-1].Open {
			line += th.Dim.Render(" · " + Dur(sts[len(sts)-1].Dur))
		}
		if w >= 80 {
			line += th.Dim.Render("  " + t.Title)
		}
		out = append(out, line)
	}
	return out
}

func (m *Model) selected() (Task, Activity, bool) {
	if m.sel >= len(m.tasks) {
		return Task{}, Activity{}, false
	}
	t := m.tasks[m.sel]
	return t, m.act[t.Ticket], true
}

// detailHead is the selected task's title line with its facts.
func (m *Model) detailHead(t Task, w int) string {
	th := m.th
	head := th.Accent.Render("▸ ") + th.Title.Render(t.Ticket) + "  " + t.Title
	if IsActive(t) {
		badge := "ACTIVE"
		if a := m.act[t.Ticket]; Working(a, m.now) {
			badge = "WORKING NOW"
		} else if w := Waiting(t, a); w != "" {
			badge = w
		}
		head = th.Active.Render(m.activeMark(t)+" "+t.Ticket+" "+badge) + "  " + t.Title
	}
	var facts []string
	if t.HP > 0 {
		facts = append(facts, fmt.Sprintf("HP %d", t.HP))
	} else if FlowIndex(t) >= 2 {
		facts = append(facts, th.Warn.Render("no HP"))
	}
	if t.Attempt > 0 {
		facts = append(facts, fmt.Sprintf("attempt %d", t.Attempt))
	}
	if t.Rejections > 0 {
		facts = append(facts, th.Warn.Render(fmt.Sprintf("⟲ returned %d", t.Rejections)))
	}
	right := strings.Join(facts, " · ")
	return pad("  "+ansi.Truncate(head, max(w-ansi.StringWidth(right)-4, 10), "…"), right, w)
}

// boardBody is the Board view: the columns, then the selected task (head,
// next step, steps) and the agents, as room allows.
func (m *Model) boardBody(w, h int) []string {
	secs := []section{}
	if t, a, ok := m.selected(); ok {
		head := m.detailHead(t, w)
		if next := NextStep(t); next != "" {
			head += "\n  " + m.th.Dim.Render("Next  ") + next
		}
		secs = append(secs,
			sec(1, head),
			sec(3, Schema(m.tasks, m.act, m.now, m.frame, w, m.o.Anim, m.th)),
			sec(4, Bars(t, a, m.now, m.frame, w, m.o.Anim, m.th)))
	}
	// The board takes what the rest leaves, at least most of the screen.
	rest := len(fit(secs, h/2))
	board := Board(m.tasks, m.act, m.now, m.selT, m.frame, w, h-rest-1, m.o.Anim, m.th)
	return fit(append([]section{{prio: 0, lines: board}}, secs...), h)
}

// compactBody is for small panes: one line per task, then one line on what
// the agent does on the selected task.
func (m *Model) compactBody(w, h int) []string {
	th := m.th
	list := m.listLines(w, false)
	t, a, ok := m.selected()
	var agent string
	if ok && !a.LastAt.IsZero() {
		agent = "  " + th.Title.Render(t.Ticket) + " "
		if len(a.Running) > 0 {
			agent += th.Active.Render(Spin(m.frame, m.o.Anim) + " " + stepName(a.Running[0]))
		} else if a.Ended {
			agent += th.Dim.Render("agent stopped " + Dur(m.now.Sub(a.LastAt)) + " ago")
		} else {
			agent += th.Dim.Render("last call " + Dur(m.now.Sub(a.LastAt)) + " ago")
		}
		agent += th.Dim.Render(fmt.Sprintf(" · %d calls · %d err", a.Tools, a.Errors))
	}
	room := h
	if agent != "" {
		room--
	}
	if len(list) > room {
		// Keep the selected line in view.
		start := min(max(m.sel-room+1, 0), len(list)-room)
		list = list[start : start+room]
		if room > 0 && start+room < len(m.tasks) {
			list[room-1] = th.Dim.Render(fmt.Sprintf("  +%d more", len(m.tasks)-(start+room)+1))
		}
	}
	if agent != "" {
		list = append(list, agent)
	}
	// Spare rows: where the agent's time went, as one bar.
	if mix := strings.Split(Mix(m.mix, w, th), "\n"); len(mix) == 3 && h-len(list) >= 3 {
		list = append(list, "", mix[1])
	}
	return list
}

func (m *Model) activeCount() int {
	n := 0
	for _, t := range m.tasks {
		if IsActive(t) {
			n++
		}
	}
	return n
}

// activeMark pulses while the agent works on the task.
func (m *Model) activeMark(t Task) string {
	if !Working(m.act[t.Ticket], m.now) {
		return "▶"
	}
	if m.o.Anim && m.frame%10 >= 5 {
		return "▷"
	}
	return "▶"
}

// pad puts left and right on one line of width w.
func pad(left, right string, w int) string {
	gap := w - ansi.StringWidth(left) - ansi.StringWidth(right)
	if gap < 1 {
		return left + " " + right
	}
	return left + strings.Repeat(" ", gap) + right
}
