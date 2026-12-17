package watch

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/Avanxo-Technology/hdf/cli/internal/notes"
)

// Points sums the HP of the plans in progress.
type Points struct {
	Done int // HP of the closed tasks
	Flow int // HP of the tasks from executing on (blocked ones where they stopped)
	Todo int // HP of the tasks not started yet (planning, ready)
	NoHP int // open tasks without HP
}

// Total is the HP of the plans in progress.
func (p Points) Total() int { return p.Done + p.Flow + p.Todo }

// CountPoints sums the HP of open and closed tasks.
func CountPoints(open, closed []Task) Points {
	var p Points
	for _, t := range closed {
		p.Done += t.HP
	}
	exec := FlowIndex(Task{State: notes.Executing})
	for _, t := range open {
		switch {
		case t.HP == 0:
			p.NoHP++
		case FlowIndex(t) >= exec:
			p.Flow += t.HP
		default:
			p.Todo += t.HP
		}
	}
	return p
}

// PointsLine draws the plan's HP as one bar: done, in flow, to do. Without
// color the three parts keep their own glyph.
func PointsLine(p Points, width int, th Theme) string {
	head := "  " + th.Title.Render("Points") + "  "
	tot := p.Total()
	if tot == 0 {
		line := head + th.Dim.Render("no HP estimated yet")
		if p.NoHP > 0 {
			line += th.Warn.Render(fmt.Sprintf(" · %d %s without HP", p.NoHP, plural(p.NoHP, "task", "tasks")))
		}
		return ansi.Truncate(line, width, "…")
	}
	text := fmt.Sprintf(" %d%% done", int(math.Round(100*float64(p.Done)/float64(tot))))
	parts := th.Done.Render(fmt.Sprintf("█ %d done", p.Done)) + th.Dim.Render(" · ") +
		th.Accent.Render(fmt.Sprintf("▓ %d in flow", p.Flow)) + th.Dim.Render(" · ") +
		fmt.Sprintf("░ %d to do", p.Todo) + th.Dim.Render(fmt.Sprintf(" · of %d HP", tot))
	if p.NoHP > 0 {
		parts += th.Warn.Render(fmt.Sprintf(" · %d %s without HP", p.NoHP, plural(p.NoHP, "task", "tasks")))
	}
	bw := min(30, width-ansi.StringWidth(head+text)-ansi.StringWidth(parts)-4)
	if bw < 10 {
		// Narrow: the numbers alone.
		return ansi.Truncate(head+th.Title.Render(fmt.Sprintf("%d/%d HP done", p.Done, tot))+th.Dim.Render(fmt.Sprintf(" · %d in flow", p.Flow)), width, "…")
	}
	cell := func(n int) int { return int(math.Round(float64(bw) * float64(n) / float64(tot))) }
	d, f := cell(p.Done), cell(p.Flow)
	if d+f > bw {
		f = bw - d
	}
	bar := th.Done.Render(strings.Repeat("█", d)) + th.Accent.Render(strings.Repeat("▓", f)) + th.Dim.Render(strings.Repeat("░", bw-d-f))
	return ansi.Truncate(head+bar+th.Title.Render(text)+"   "+parts, width, "…")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// Crew draws who is active now on one line: the specialist with the tasks
// that wait for them, and each agent function with what it does.
func Crew(ts []Task, act map[string]Activity, now time.Time, frame, width int, anim bool, th Theme) string {
	bs := boxes(ts, act, now)
	var parts, short []string
	for _, b := range bs {
		name := fnTitle(b.fn)
		switch {
		case b.fn == "specialist" && len(b.tickets) > 0:
			parts = append(parts, th.Warn.Render("● "+name)+fmt.Sprintf(" %d waiting", len(b.tickets)))
			short = append(short, th.Warn.Render("● "+name))
		case b.working:
			what := strings.Join(b.tickets, " ")
			if b.doing != "" {
				what += th.Dim.Render(" · " + b.doing)
			}
			parts = append(parts, th.Active.Render(Spin(frame, anim)+" "+name)+" "+what)
			short = append(short, th.Active.Render(Spin(frame, anim)+" "+name))
		case len(b.tickets) > 0:
			parts = append(parts, th.Accent.Render("◉ "+name)+" "+strings.Join(b.tickets, " ")+th.Dim.Render(" · idle"))
			short = append(short, th.Accent.Render("◉ "+name))
		default:
			parts = append(parts, th.Dim.Render("○ "+name))
			short = append(short, th.Dim.Render("○ "+name))
		}
	}
	head := "  " + th.Title.Render("Who's on") + "  "
	line := head + strings.Join(parts, "   ")
	if ansi.StringWidth(line) > width {
		line = head + strings.Join(short, "  ")
	}
	return ansi.Truncate(line, width, "…")
}

// NextStep says what the task needs next and who does it.
func NextStep(t Task) string {
	switch t.State {
	case notes.Backlog, "":
		return "Specialist opens planning"
	case notes.Planning:
		return "the planner agrees the criteria and the HP"
	case notes.Ready:
		return "Specialist starts the execution"
	case notes.Executing:
		return "Generator builds the deliverable"
	case notes.Evaluating:
		switch t.Result {
		case "fail":
			return "Generator reworks what failed"
		case "":
			return "Evaluator checks the criteria"
		}
		return "Specialist reads the evaluation (" + t.Result + ")" // notes from before awaiting_review
	case notes.AwaitingReview:
		return "Specialist starts the review"
	case notes.InternalAcceptance:
		return "Specialist reviews before delivery"
	case notes.Delivery:
		if t.Internal {
			return "Specialist closes the task (internal: no client verdict)"
		}
		return "Specialist delivers to the client"
	case notes.Verdict:
		return "Client gives the verdict"
	case notes.Blocked:
		if t.Reason == "qa_not_deployed" {
			return "QA gets the work (merge and deploy), then the Evaluator runs again"
		}
		if t.Reason == "qa_no_access" {
			return "The Evaluator gets access to QA, or a person checks the QA criteria"
		}
		if t.Reason != "" {
			return "Specialist removes the block: " + t.Reason
		}
		return "Specialist removes the block"
	}
	return ""
}

// inState is how long the task has been in its current state.
func inState(t Task, now time.Time) time.Duration {
	for _, iv := range t.Intervals {
		if iv.End.IsZero() {
			return now.Sub(iv.Start)
		}
	}
	return 0
}
