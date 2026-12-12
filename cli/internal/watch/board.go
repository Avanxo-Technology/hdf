package watch

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/Avanxo-Technology/hdf/cli/internal/notes"
)

// boardMinCol is the narrowest column with cards; below it the board
// becomes a list grouped by step. An empty column takes boardEmptyCol.
const (
	boardMinCol   = 14
	boardEmptyCol = 8
)

// boardSteps are the board's columns: planning to verdict, with backlog only
// when a task is there.
func boardSteps(ts []Task) []int {
	var out []int
	for _, t := range ts {
		if FlowIndex(t) == 0 {
			out = append(out, 0)
			break
		}
	}
	for i := 1; i < len(Flow)-1; i++ {
		out = append(out, i)
	}
	return out
}

// column is the board's column of a task; -1 when it has none.
func column(t Task) int {
	return FlowIndex(t)
}

// Board draws the open tasks as columns, one per HDF step, joined by a line
// like stations. A card is the ticket with its HP, the title and what
// happens now. height bounds the cards; extra ones collapse into "+N more".
func Board(ts []Task, act map[string]Activity, now time.Time, selT string, frame, width, height int, anim bool, th Theme) []string {
	steps := boardSteps(ts)
	cols := make([][]Task, len(steps))
	for _, t := range ts {
		for i, s := range steps {
			if column(t) == s {
				cols[i] = append(cols[i], t)
			}
		}
	}
	// Empty columns stay narrow; the others share the rest.
	full := 0
	for _, c := range cols {
		if len(c) > 0 {
			full++
		}
	}
	// Two spaces between columns, one when two do not leave room.
	gap, colW := 0, 0
	for _, g := range []int{2, 1} {
		gap = g
		colW = (width - 2 - gap*(len(steps)-1) - boardEmptyCol*(len(steps)-full)) / max(full, 1)
		if colW >= boardMinCol {
			break
		}
	}
	if colW < boardMinCol {
		return boardList(ts, act, now, selT, frame, width, anim, th)
	}
	colW = min(colW, 36)
	widths := make([]int, len(steps))
	for i, c := range cols {
		widths[i] = boardEmptyCol
		if len(c) > 0 {
			widths[i] = colW
		}
	}
	cellW := func(s string, w int) string {
		s = ansi.Truncate(s, w, "…")
		return s + strings.Repeat(" ", max(w-ansi.StringWidth(s), 0))
	}

	// Head: the step, its count and HP, and the station line.
	var name, count, track strings.Builder
	for i, s := range steps {
		hp, blocked, working := 0, false, false
		for _, t := range cols[i] {
			hp += t.HP
			blocked = blocked || t.State == notes.Blocked
			working = working || Working(act[t.Ticket], now)
		}
		n := label(Flow[s], false)
		if len(cols[i]) == 0 {
			n = label(Flow[s], true) // empty columns are narrow
		}
		node, nst := "○", th.Dim
		switch {
		case working:
			node, nst = Spin(frame, anim), th.Active
		case blocked:
			node, nst = "✖", th.Bad
		case len(cols[i]) > 0:
			node, nst = "◉", th.Accent
		}
		cell := func(s string) string { return cellW(s, widths[i]) }
		if len(cols[i]) > 0 {
			name.WriteString(th.Title.Render(cell(n)))
			count.WriteString(th.Dim.Render(cell(fmt.Sprintf("%d %s · %d HP", len(cols[i]), plural(len(cols[i]), "task", "tasks"), hp))))
		} else {
			name.WriteString(th.Dim.Render(cell(n)))
			count.WriteString(th.Dim.Render(cell("empty")))
		}
		line := strings.Repeat("─", widths[i]-1)
		if i < len(steps)-1 {
			line += strings.Repeat("─", gap)
		}
		track.WriteString(nst.Render(node) + th.Dim.Render(line))
		if i < len(steps)-1 {
			name.WriteString(strings.Repeat(" ", gap))
			count.WriteString(strings.Repeat(" ", gap))
		}
	}
	out := []string{"  " + name.String(), "  " + count.String(), "  " + track.String(), ""}

	// Cards: five lines each with the blank line after it.
	room := max(height-len(out), 5)
	cards := make([][]string, len(steps))
	for i, col := range cols {
		shown := col
		if len(col)*5 > room+1 {
			// Not all fit: keep one line for "+N more", and keep the
			// selected task in view.
			shown = slices.Clone(col[:max((room-1)/5, 1)])
			if k := slices.IndexFunc(col, func(t Task) bool { return t.Ticket == selT }); k >= len(shown) {
				shown[len(shown)-1] = col[k]
			}
		}
		for _, t := range shown {
			cards[i] = append(cards[i], card(t, act[t.Ticket], now, t.Ticket == selT, frame, colW, anim, th)...)
			cards[i] = append(cards[i], "")
		}
		if n := len(col) - len(shown); n > 0 {
			cards[i][len(cards[i])-1] = th.Dim.Render(fmt.Sprintf("+%d more", n))
		}
	}
	rows := 0
	for _, c := range cards {
		rows = max(rows, len(c))
	}
	for r := 0; r < rows && r < room; r++ {
		var b strings.Builder
		for i := range steps {
			s := ""
			if r < len(cards[i]) {
				s = cards[i][r]
			}
			b.WriteString(cellW(s, widths[i]))
			if i < len(steps)-1 {
				b.WriteString(strings.Repeat(" ", gap))
			}
		}
		out = append(out, "  "+strings.TrimRight(b.String(), " "))
	}
	return out
}

// card is one task on the board: ticket and HP, title, what happens now.
func card(t Task, a Activity, now time.Time, sel bool, frame, w int, anim bool, th Theme) []string {
	mark, st := "◉", th.Accent
	switch {
	case t.State == notes.Blocked:
		mark, st = "✖", th.Bad
	case Working(a, now):
		mark, st = Spin(frame, anim), th.Active
	case !IsActive(t):
		mark, st = "●", th.Title
	}
	hp := th.Dim.Render(fmt.Sprintf("%d HP", t.HP))
	if t.HP == 0 {
		hp = th.Warn.Render("no HP")
	}
	cur := " "
	if sel {
		cur = th.Accent.Render("▸")
	}
	head := cur + st.Render(mark+" "+t.Ticket)
	if gap := w - ansi.StringWidth(head) - ansi.StringWidth(hp); gap >= 1 {
		head += strings.Repeat(" ", gap) + hp
	}
	tl := wrap(t.Title, w-2, 2)
	for len(tl) < 2 {
		tl = append(tl, "")
	}
	for i := range tl {
		tl[i] = "  " + tl[i]
		if !sel {
			tl[i] = th.Dim.Render(tl[i])
		}
	}
	var now3 string
	switch {
	case t.State == notes.Blocked:
		now3 = th.Bad.Render("  ✖ " + orText(t.Reason, "blocked"))
	case Working(a, now) && len(a.Running) > 0:
		now3 = th.Active.Render("  " + stepName(a.Running[0]))
	case Working(a, now):
		now3 = th.Active.Render("  agent working")
	default:
		who := owner(t.State)
		if t.State == notes.Verdict {
			who = "client"
		}
		now3 = th.Dim.Render("  " + fnTitle(who) + " " + Dur(inState(t, now)))
	}
	if t.Rejections > 0 {
		now3 += th.Warn.Render(fmt.Sprintf(" ↺%d", t.Rejections))
	}
	return []string{head, tl[0], tl[1], now3}
}

// wrap splits s into at most n lines of width w at spaces; the last line
// ends with … when text is left over.
func wrap(s string, w, n int) []string {
	words := strings.Fields(s)
	var out []string
	line := ""
	for i, word := range words {
		if line != "" && ansi.StringWidth(line)+1+ansi.StringWidth(word) > w {
			if len(out) == n-1 {
				return append(out, ansi.Truncate(line+" "+strings.Join(words[i:], " "), w, "…"))
			}
			out = append(out, ansi.Truncate(line, w, "…"))
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += word
	}
	if line != "" {
		out = append(out, ansi.Truncate(line, w, "…"))
	}
	return out
}

func orText(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// boardList is the board for narrow screens: the steps in order, each with
// its tasks on one line.
func boardList(ts []Task, act map[string]Activity, now time.Time, selT string, frame, width int, anim bool, th Theme) []string {
	var out []string
	for _, s := range boardSteps(ts) {
		var col []Task
		hp := 0
		for _, t := range ts {
			if column(t) == s {
				col = append(col, t)
				hp += t.HP
			}
		}
		if len(col) == 0 {
			out = append(out, th.Dim.Render("  ○ "+label(Flow[s], false)))
			continue
		}
		out = append(out, "  "+th.Accent.Render("◉ ")+th.Title.Render(label(Flow[s], false))+th.Dim.Render(fmt.Sprintf("  %d · %d HP", len(col), hp)))
		for _, t := range col {
			c := card(t, act[t.Ticket], now, t.Ticket == selT, 0, 0, anim, th)
			head := strings.TrimRight(ansi.Truncate(c[0], 2+ansi.StringWidth(t.Ticket)+2, ""), " ")
			hp := th.Dim.Render(fmt.Sprintf("%d HP", t.HP))
			if t.HP == 0 {
				hp = th.Warn.Render("no HP")
			}
			out = append(out, ansi.Truncate("  "+head+"  "+hp+" "+c[3]+th.Dim.Render("  "+t.Title), width, "…"))
		}
	}
	return out
}
