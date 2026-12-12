package watch

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/Avanxo-Technology/hdf/cli/internal/notes"
)

// catOrder fixes the order of categories in legends and in the mix bar.
var catOrder = []string{"edit", "test", "build", "browser", "git", "read", "http", "subagent", "hdf", "shell", "web", "mcp", "other"}

// catGlyph draws one cell of a category: a colored block, or the category's
// first letter without color.
func catGlyph(cat string, th Theme) string {
	if !th.Color {
		return cat[:1]
	}
	st, ok := th.Cats[cat]
	if !ok {
		return th.Dim.Render("█")
	}
	return st.Render("█")
}

func legend(cats []string, th Theme) string {
	var parts []string
	for _, c := range cats {
		parts = append(parts, catGlyph(c, th)+" "+c)
	}
	return th.Dim.Render("  ") + strings.Join(parts, th.Dim.Render(" · "))
}

// lane is one agent (the main session or a subagent type) on the timeline.
type lane struct {
	name  string
	steps []Step
}

func lanes(a Activity) []lane {
	byName := map[string]*lane{}
	var order []string
	add := func(s Step) {
		name := s.Agent
		if name == "" {
			name = a.Fn
			if name == "" {
				name = "agent"
			}
		}
		l, ok := byName[name]
		if !ok {
			l = &lane{name: name}
			byName[name] = l
			order = append(order, name)
		}
		l.steps = append(l.steps, s)
	}
	for _, s := range a.Window {
		add(s)
	}
	for _, s := range a.Running {
		s.OK = true
		s.Dur = -1 // running: drawn up to now
		add(s)
	}
	out := make([]lane, 0, len(order))
	for _, n := range order {
		out = append(out, *byName[n])
	}
	return out
}

// maxLanes caps the timeline height.
const maxLanes = 4

// Timeline draws one row per agent over the last Minutes: each call is a
// block in its category's color, and a running call pulses at the right edge.
func Timeline(a Activity, now time.Time, frame, width int, anim bool, th Theme) string {
	ls := lanes(a)
	if len(ls) == 0 {
		return ""
	}
	labelW := 12
	cols := width - labelW - 3
	if cols < 10 {
		return ""
	}
	cell := time.Duration(Minutes) * time.Minute / time.Duration(cols)
	idx := func(t time.Time) int { return cols - 1 - int(now.Sub(t)/cell) }
	var b strings.Builder
	b.WriteString("  " + th.Title.Render("Agents, last 30 min") + "\n")
	seen := map[string]bool{}
	for i, l := range ls {
		if i == maxLanes {
			b.WriteString("  " + th.Dim.Render(fmt.Sprintf("+%d more", len(ls)-maxLanes)) + "\n")
			break
		}
		row := make([]string, cols)
		for c := range row {
			row[c] = th.Dim.Render("·")
		}
		for _, s := range l.steps {
			start, end := s.At.Add(-s.Dur), s.At
			glyph := catGlyph(catOf(s), th)
			if s.Dur < 0 {
				start, end = s.At, now
				if anim && frame%6 >= 3 {
					glyph = th.Accent.Render("▒")
				}
			} else if !s.OK {
				glyph = th.Bad.Render("✗")
			}
			from, to := max(idx(start), 0), min(idx(end), cols-1)
			if to < 0 {
				continue
			}
			for c := from; c <= max(to, from); c++ {
				row[c] = glyph
			}
			seen[catOf(s)] = true
		}
		name := ansi.Truncate(l.name, labelW, "…")
		b.WriteString(fmt.Sprintf("  %-*s %s\n", labelW, name, strings.Join(row, "")))
	}
	axis := fmt.Sprintf("%*s-30m%s now", labelW+1, "", strings.Repeat(" ", max(cols-8, 1)))
	b.WriteString(th.Dim.Render(axis) + "\n")
	var cats []string
	for _, c := range catOrder {
		if seen[c] {
			cats = append(cats, c)
		}
	}
	b.WriteString(ansi.Truncate(legend(cats, th), width, "…"))
	return b.String()
}

// MixShares is the share of tool time by category, in catOrder.
func MixShares(a Activity) map[string]float64 {
	var total time.Duration
	for _, d := range a.CatBusy {
		total += d
	}
	out := map[string]float64{}
	if total <= 0 {
		return out
	}
	for c, d := range a.CatBusy {
		out[c] = float64(d) / float64(total)
	}
	return out
}

// Mix draws one stacked bar of where the agent's tool time went. shares are
// the animated fractions (they glide to MixShares).
func Mix(shares map[string]float64, width int, th Theme) string {
	bw := width - 4
	if bw < 10 || len(shares) == 0 {
		return ""
	}
	type seg struct {
		cat string
		f   float64
	}
	var segs []seg
	for _, c := range catOrder {
		if f := shares[c]; f > 0.001 {
			segs = append(segs, seg{c, f})
		}
	}
	var bar strings.Builder
	used := 0
	var labels []string
	for i, s := range segs {
		n := int(s.f*float64(bw) + 0.5)
		if i == len(segs)-1 {
			n = bw - used
		}
		n = max(min(n, bw-used), 0)
		for j := 0; j < n; j++ {
			bar.WriteString(catGlyph(s.cat, th))
		}
		used += n
		labels = append(labels, fmt.Sprintf("%s %s %d%%", catGlyph(s.cat, th), s.cat, int(s.f*100+0.5)))
	}
	return "  " + th.Title.Render("Where the time went") + "\n  " + bar.String() + "\n" +
		ansi.Truncate("  "+strings.Join(labels, th.Dim.Render(" · ")), width, "…")
}

// functions are the HDF agent functions in flow order, as boxes.
var functions = []string{"specialist", "planner", "generator", "evaluator"}

// owner is the function that holds a task in a state.
func owner(state string) string {
	switch state {
	case notes.Backlog, notes.Ready, notes.AwaitingReview, notes.InternalAcceptance, notes.Delivery, notes.Verdict, notes.Blocked:
		return "specialist" // a blocked task waits for the specialist to remove the block
	case notes.Planning:
		return "planner"
	case notes.Executing:
		return "generator"
	case notes.Evaluating:
		return "evaluator"
	}
	return ""
}

// box is what one function is doing.
type box struct {
	fn      string
	tickets []string
	working bool
	doing   string // running call
	subs    []Step
}

func boxes(ts []Task, act map[string]Activity, now time.Time) []box {
	bs := make([]box, len(functions))
	for i, f := range functions {
		bs[i].fn = f
	}
	at := func(fn string) *box {
		for i := range bs {
			if bs[i].fn == fn {
				return &bs[i]
			}
		}
		return nil
	}
	has := func(b *box, ticket string) bool {
		for _, x := range b.tickets {
			if x == ticket {
				return true
			}
		}
		return false
	}
	for _, t := range ts {
		// The task sits with the function that holds its state...
		if b := at(owner(t.State)); b != nil {
			b.tickets = append(b.tickets, t.Ticket)
		}
		// ...and the function that really works on it now is the one the
		// activity says, which may differ for a moment after a move.
		a := act[t.Ticket]
		if !Working(a, now) {
			continue
		}
		b := at(a.Fn)
		if b == nil {
			continue
		}
		b.working = true
		if !has(b, t.Ticket) {
			b.tickets = append(b.tickets, t.Ticket)
		}
		if len(a.Running) > 0 && b.doing == "" {
			b.doing = stepName(Step{Tool: a.Running[0].Tool, Cat: a.Running[0].Cat})
		}
		b.subs = append(b.subs, a.Subs...)
	}
	return bs
}

func fnTitle(f string) string { return strings.ToUpper(f[:1]) + f[1:] }

// Schema draws the HDF agent functions as boxes joined by arrows; an arrow
// carries a moving dot into a function that works now. Subagents hang under
// their function. Narrow screens get one line per function.
func Schema(ts []Task, act map[string]Activity, now time.Time, frame, width int, anim bool, th Theme) string {
	bs := boxes(ts, act, now)
	const conn = 5
	bw := (width - 2 - conn*(len(bs)-1)) / len(bs)
	if bw < 12 {
		return schemaList(bs, now, frame, anim, th)
	}
	bw = min(bw, 24)
	inner := bw - 2
	style := func(b box) func(string) string {
		switch {
		case b.working:
			return func(s string) string { return th.Active.Render(s) }
		case len(b.tickets) > 0:
			return func(s string) string { return th.Accent.Render(s) }
		}
		return func(s string) string { return th.Dim.Render(s) }
	}
	cellText := func(s string) string {
		s = ansi.Truncate(s, inner, "…")
		return s + strings.Repeat(" ", inner-ansi.StringWidth(s))
	}
	rows := make([]strings.Builder, 5)
	for i, b := range bs {
		st := style(b)
		mark := "○"
		if b.working {
			mark = Spin(frame, anim)
		} else if len(b.tickets) > 0 {
			mark = "◉"
		}
		line2 := "idle"
		if len(b.tickets) > 0 {
			line2 = strings.Join(b.tickets, " ")
		}
		line3 := ""
		switch {
		case b.doing != "":
			line3 = b.doing
		case b.working:
			line3 = "working"
		case len(b.tickets) > 0:
			line3 = "waiting"
		}
		top, bot := "╭"+strings.Repeat("─", inner)+"╮", "╰"+strings.Repeat("─", inner)+"╯"
		if b.working {
			top, bot = "┏"+strings.Repeat("━", inner)+"┓", "┗"+strings.Repeat("━", inner)+"┛"
		}
		side := "│"
		if b.working {
			side = "┃"
		}
		rows[0].WriteString(st(top))
		rows[1].WriteString(st(side) + st(cellText(mark+" "+fnTitle(b.fn))) + st(side))
		rows[2].WriteString(st(side) + cellText(line2) + st(side))
		rows[3].WriteString(st(side) + th.Dim.Render(cellText(line3)) + st(side))
		rows[4].WriteString(st(bot))
		if i < len(bs)-1 {
			next := bs[i+1]
			arrow := th.Dim.Render(" ──▶ ")
			if next.working {
				// A dot runs along the arrow into the working function.
				p := 0
				if anim {
					p = frame / 2 % 3
				}
				a := []rune(" ───▶")
				a[1+p] = '•'
				arrow = th.Active.Render(string(a))
			}
			rows[0].WriteString(strings.Repeat(" ", conn))
			rows[1].WriteString(strings.Repeat(" ", conn))
			rows[2].WriteString(arrow)
			rows[3].WriteString(strings.Repeat(" ", conn))
			rows[4].WriteString(strings.Repeat(" ", conn))
		}
	}
	var b strings.Builder
	b.WriteString("  " + th.Title.Render("Agents now") + "\n")
	for _, r := range rows {
		b.WriteString("  " + r.String() + "\n")
	}
	// The return path: evaluator and specialist send work back to the generator.
	back := "  " + strings.Repeat(" ", bw*2+conn*2+bw/2) + "▲" + strings.Repeat("─", max(bw+conn-1, 1)) + "╯ returns"
	b.WriteString(th.Dim.Render(ansi.Truncate(back, width, "")) + "\n")
	for i, bx := range bs {
		for _, s := range bx.subs {
			pad := 2 + i*(bw+conn) + 2
			b.WriteString(strings.Repeat(" ", pad) + th.Active.Render("└─ "+Spin(frame, anim)+" "+s.Agent) + th.Dim.Render(" "+Dur(now.Sub(s.At))) + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func schemaList(bs []box, now time.Time, frame int, anim bool, th Theme) string {
	var b strings.Builder
	b.WriteString("  " + th.Title.Render("Agents now") + "\n")
	for _, bx := range bs {
		mark, st := "○", th.Dim
		if bx.working {
			mark, st = Spin(frame, anim), th.Active
		} else if len(bx.tickets) > 0 {
			mark, st = "◉", th.Accent
		}
		line := fmt.Sprintf("  %s %-10s", mark, fnTitle(bx.fn))
		what := "idle"
		if len(bx.tickets) > 0 {
			what = strings.Join(bx.tickets, " ")
		}
		if bx.doing != "" {
			what += " · " + bx.doing
		}
		b.WriteString(st.Render(line) + " " + what + "\n")
		for _, s := range bx.subs {
			b.WriteString("    " + th.Active.Render("└─ "+s.Agent) + th.Dim.Render(" "+Dur(now.Sub(s.At))) + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
