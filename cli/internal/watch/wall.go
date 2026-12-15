package watch

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Avanxo-Technology/hdf/cli/internal/notes"
)

// The wall view (`hdf watch --wall`) is one project in one pane of an office
// screen that tmux splits: read from a distance, no keys but quit. A band on
// top carries the project and its status color; alerts rise to the top and
// also go to the pane title, which tmux can show on the pane border.

// Alert levels.
const (
	levelOK = iota
	levelWarn
	levelBad
)

// Alert is one thing on the wall that needs a person.
type Alert struct {
	Level int
	Text  string
}

// Wait limits before a step counts as waiting too long.
const (
	waitClient = 48 * time.Hour // delivery and verdict: the client
	waitReady  = 24 * time.Hour // ready: nobody started it
)

// Alerts lists what needs a person, worst first.
func Alerts(ts []Task, act map[string]Activity, now time.Time, wip, limit int) []Alert {
	var out []Alert
	if limit > 0 && wip > limit {
		out = append(out, Alert{levelBad, fmt.Sprintf("WIP over the limit: %d of %d HP", wip, limit)})
	}
	for _, t := range ts {
		d := inState(t, now)
		switch {
		case t.State == notes.Blocked:
			out = append(out, Alert{levelBad, fmt.Sprintf("%s blocked %s: %s", t.Ticket, Dur(d), orText(t.Reason, "no reason given"))})
		case Waiting(t, act[t.Ticket]) == "AGENT STOPPED":
			out = append(out, Alert{levelWarn, t.Ticket + " agent stopped in executing"})
		case (t.State == notes.Delivery || t.State == notes.Verdict) && !t.Internal && d > waitClient:
			out = append(out, Alert{levelWarn, fmt.Sprintf("%s waits for the client %s", t.Ticket, Dur(d))})
		case t.State == notes.AwaitingReview && d > waitReady:
			out = append(out, Alert{levelWarn, fmt.Sprintf("%s waits for review %s", t.Ticket, Dur(d))})
		case t.State == notes.Ready && d > waitReady:
			out = append(out, Alert{levelWarn, fmt.Sprintf("%s ready, not started for %s", t.Ticket, Dur(d))})
		case t.HP == 0 && FlowIndex(t) >= FlowIndex(Task{State: notes.Ready}):
			out = append(out, Alert{levelWarn, t.Ticket + " has no HP"})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Level > out[j].Level })
	return out
}

func worst(as []Alert) int {
	if len(as) == 0 {
		return levelOK
	}
	return as[0].Level
}

// wallTitle is the pane title: tmux shows it on the border with
// pane-border-status, so an alert reads from across the room.
func (m *Model) wallTitle() string {
	as := Alerts(m.tasks, m.act, m.now, WIP(m.tasks, m.o.BlockedInWIP), m.o.WIPLimit)
	p := CountPoints(m.tasks, m.closed)
	switch worst(as) {
	case levelBad:
		return fmt.Sprintf("✖ %s · %d %s", m.o.Project, len(as), plural(len(as), "alert", "alerts"))
	case levelWarn:
		return fmt.Sprintf("! %s · %d to check", m.o.Project, len(as))
	}
	if p.Total() > 0 {
		return fmt.Sprintf("● %s · %d%% done", m.o.Project, pct(p))
	}
	return "● " + m.o.Project
}

func pct(p Points) int {
	if p.Total() == 0 {
		return 0
	}
	return int(math.Round(100 * float64(p.Done) / float64(p.Total())))
}

// digits are 3x5 block figures for the big percentage.
var digits = map[rune][5]string{
	'0': {"███", "█ █", "█ █", "█ █", "███"}, '1': {" █ ", "██ ", " █ ", " █ ", "███"},
	'2': {"███", "  █", "███", "█  ", "███"}, '3': {"███", "  █", " ██", "  █", "███"},
	'4': {"█ █", "█ █", "███", "  █", "  █"}, '5': {"███", "█  ", "███", "  █", "███"},
	'6': {"███", "█  ", "███", "█ █", "███"}, '7': {"███", "  █", "  █", "  █", "  █"},
	'8': {"███", "█ █", "███", "█ █", "███"}, '9': {"███", "█ █", "███", "  █", "███"},
	'%': {"█ █", "  █", " █ ", "█  ", "█ █"},
}

// Big draws s (digits and %) five rows tall.
func Big(s string) []string {
	rows := make([]string, 5)
	for i, r := range s {
		g, ok := digits[r]
		if !ok {
			continue
		}
		for k := range rows {
			if i > 0 {
				rows[k] += " "
			}
			rows[k] += g[k]
		}
	}
	return rows
}

// band is the full-width status line on top of the pane.
func (m *Model) band(w int, as []Alert) string {
	th := m.th
	text := " " + m.o.Project
	right := m.now.In(m.o.TZ).Format("15:04") + " "
	mark := "●"
	switch worst(as) {
	case levelBad:
		mark = "✖"
		text += fmt.Sprintf(" · %d %s", len(as), plural(len(as), "alert", "alerts"))
	case levelWarn:
		mark = "!"
		text += fmt.Sprintf(" · %d to check", len(as))
	default:
		text += " · all flowing"
	}
	text = " " + mark + text
	line := pad(text, right, w)
	if !th.Color {
		return ansi.Truncate(line, w, "")
	}
	bg := lipgloss.Color("2")
	switch worst(as) {
	case levelBad:
		bg = lipgloss.Color("1")
		// The band pulses while something is blocked.
		if m.o.Anim && m.frame%20 >= 14 {
			bg = lipgloss.Color("9")
		}
	case levelWarn:
		bg = lipgloss.Color("3")
	}
	return lipgloss.NewStyle().Background(bg).Foreground(lipgloss.Color("0")).Bold(true).Render(ansi.Truncate(line, w, ""))
}

// stations is the flow as one line: each step with its task count.
func stations(ts []Task, act map[string]Activity, now time.Time, frame, w int, anim bool, th Theme) string {
	short := w < 90
	var parts []string
	for i := 1; i < len(Flow)-1; i++ {
		n, blocked, working := 0, false, false
		for _, t := range ts {
			if FlowIndex(t) == i {
				n++
				blocked = blocked || t.State == notes.Blocked
				working = working || Working(act[t.Ticket], now)
			}
		}
		name := label(Flow[i], short)
		switch {
		case working:
			parts = append(parts, th.Active.Render(Spin(frame, anim)+" "+name+fmt.Sprintf(" %d", n)))
		case blocked:
			parts = append(parts, th.Bad.Render("✖ "+name+fmt.Sprintf(" %d", n)))
		case n > 0:
			parts = append(parts, th.Accent.Render("◉ ")+th.Title.Render(name+fmt.Sprintf(" %d", n)))
		default:
			parts = append(parts, th.Dim.Render("○ "+name))
		}
	}
	line := "  " + strings.Join(parts, th.Dim.Render(" ─ "))
	if ansi.StringWidth(line) > w {
		line = "  " + strings.Join(parts, " ")
	}
	return ansi.Truncate(line, w, "…")
}

// wallRender draws one project for an office screen. Three sizes: a large
// pane gets the big figure, the flow, the crew, alerts and active tasks; a
// medium pane drops the tasks; a small pane keeps the band, one line of
// figures and the worst alert.
func (m *Model) wallRender() string {
	th := m.th
	w, h := max(m.width, 20), max(m.height, 3)
	as := Alerts(m.tasks, m.act, m.now, WIP(m.tasks, m.o.BlockedInWIP), m.o.WIPLimit)
	p := CountPoints(m.tasks, m.closed)
	out := []string{m.band(w, as)}

	alertLine := func(a Alert) string {
		st, mark := th.Warn, "!"
		if a.Level == levelBad {
			st, mark = th.Bad, "✖"
		}
		return ansi.Truncate("  "+st.Render(mark+" "+a.Text), w, "…")
	}
	figures := fmt.Sprintf("%d of %d HP done · %d in flow · %d to do · %d open %s",
		p.Done, p.Total(), p.Flow, p.Todo, len(m.tasks), plural(len(m.tasks), "task", "tasks"))

	switch {
	case m.err != nil && len(m.tasks) == 0:
		out = append(out, "", "  "+th.Bad.Render("Cannot read the tasks"), "  "+th.Dim.Render(ansi.Truncate(m.err.Error(), w-4, "…")))
	case m.loading && len(m.tasks) == 0:
		out = append(out, "", "  "+th.Accent.Render(Spin(m.frame, m.o.Anim))+" reading tasks…")
	case w < 45 || h < 10:
		out = append(out, ansi.Truncate("  "+th.Title.Render(fmt.Sprintf("%d%%", pct(p)))+th.Dim.Render(" · "+figures), w, "…"))
		for _, a := range as {
			out = append(out, alertLine(a))
		}
	default:
		// The big figure, with the bar and the numbers beside it.
		big := Big(fmt.Sprintf("%d%%", pct(p)))
		bw := ansi.StringWidth(big[0])
		side := w - bw - 8
		bar := ""
		if tot := p.Total(); tot > 0 && side >= 10 {
			n := min(side, 40)
			d := int(math.Round(float64(n) * float64(p.Done) / float64(tot)))
			f := min(int(math.Round(float64(n)*float64(p.Flow)/float64(tot))), n-d)
			bar = th.Done.Render(strings.Repeat("█", d)) + th.Accent.Render(strings.Repeat("▓", f)) + th.Dim.Render(strings.Repeat("░", n-d-f))
		}
		right := []string{"", bar, ansi.Truncate(figures, max(side, 0), "…"), "", ""}
		if p.NoHP > 0 {
			right[3] = th.Warn.Render(ansi.Truncate(fmt.Sprintf("%d open %s without HP", p.NoHP, plural(p.NoHP, "task", "tasks")), max(side, 0), "…"))
		}
		if h < 16 {
			// Medium pane: the figure in one line, the bar beside it.
			big, right = []string{th.Title.Render(fmt.Sprintf("%d%%", pct(p)))}, []string{bar + "  " + ansi.Truncate(figures, max(side-4, 0), "…")}
		}
		out = append(out, "")
		for k := range big {
			out = append(out, ansi.Truncate("  "+th.Title.Render(big[k])+"    "+right[k], w, "…"))
		}
		out = append(out, "", stations(m.tasks, m.act, m.now, m.frame, w, m.o.Anim, th))
		out = append(out, Crew(m.tasks, m.act, m.now, m.frame, w, m.o.Anim, th))
		room := h - len(out) - 1
		if len(as) > 0 && room > 1 {
			out = append(out, "")
			shown := min(len(as), max(room-1, 1))
			if h >= 18 {
				shown = min(shown, 4)
			}
			for _, a := range as[:shown] {
				out = append(out, alertLine(a))
			}
			if len(as) > shown {
				out = append(out, "  "+th.Dim.Render(fmt.Sprintf("+%d more", len(as)-shown)))
			}
		}
		// Then, as room allows: the tasks in execution and what waits for
		// a person, one line each.
		if room = h - len(out) - 1; room >= 3 {
			var running []string
			for _, t := range m.tasks {
				if IsActive(t) {
					running = append(running, ansi.Truncate("  "+th.Active.Render(m.activeMark(t)+" "+t.Ticket)+"  "+MiniPipeline(t, th)+"  "+t.Title, w, "…"))
				}
			}
			if len(running) > 0 {
				out = append(out, "", "  "+th.Dim.Render("In execution"))
				out = append(out, running[:min(len(running), room-2)]...)
			}
		}
		if room = h - len(out) - 1; room >= 3 {
			var waits []string
			for _, t := range m.tasks {
				if owner(t.State) != "specialist" || t.State == notes.Blocked {
					continue // blocked ones are already alerts
				}
				waits = append(waits, ansi.Truncate("  "+th.Warn.Render("● "+t.Ticket)+th.Dim.Render(fmt.Sprintf("  %-9s %6s  ", label(t.State, true), Dur(inState(t, m.now))))+NextStep(t), w, "…"))
			}
			if len(waits) > 0 {
				out = append(out, "", "  "+th.Dim.Render("With the specialist"))
				out = append(out, waits[:min(len(waits), room-2)]...)
			}
		}
	}
	if len(out) > h {
		out = out[:h]
	}
	for len(out) < h-1 {
		out = append(out, "")
	}
	if len(out) < h {
		status := "read just now"
		if !m.loadedAt.IsZero() && m.now.Sub(m.loadedAt) >= 2*time.Second {
			status = "read " + Dur(m.now.Sub(m.loadedAt)) + " ago"
		}
		out = append(out, th.Dim.Render(ansi.Truncate("  "+status, w, "")))
	}
	for i, l := range out {
		out[i] = ansi.Truncate(l, w, "…")
	}
	return strings.Join(out, "\n")
}
