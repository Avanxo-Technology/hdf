package watch

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Avanxo-Technology/hdf/cli/internal/notes"
)

// Flow is the HDF main line, the steps the view draws.
var Flow = []string{notes.Backlog, notes.Planning, notes.Ready, notes.Executing, notes.Evaluating,
	notes.AwaitingReview, notes.InternalAcceptance, notes.Delivery, notes.Verdict, notes.Closure}

var shortName = map[string]string{
	notes.Backlog: "backlog", notes.Planning: "plan", notes.Ready: "ready", notes.Executing: "exec",
	notes.Evaluating: "eval", notes.AwaitingReview: "await", notes.InternalAcceptance: "accept", notes.Delivery: "deliver",
	notes.Verdict: "verdict", notes.Closure: "close", notes.Blocked: "blocked",
}

var longName = map[string]string{notes.AwaitingReview: "awaiting review", notes.InternalAcceptance: "acceptance"}

// waitsFor names who a task waits for in a waiting state. Time in these
// states is flow time, not work on the task: the view keeps it apart.
// The other states are work, except verdict and closure, which only record
// the client's answer and the end.
var waitsFor = map[string]string{
	notes.Backlog:        "specialist",
	notes.Ready:          "specialist",
	notes.AwaitingReview: "specialist",
	notes.Delivery:       "client",
	notes.Blocked:        "unblock",
}

// workStates are the states where someone works on the task.
var workStates = []string{notes.Planning, notes.Executing, notes.Evaluating, notes.InternalAcceptance}

// Split sums the time in work states and in waiting states.
func Split(sts []StateTime) (work, wait time.Duration) {
	for _, s := range sts {
		switch {
		case slices.Contains(workStates, s.State):
			work += s.Dur
		case waitsFor[s.State] != "":
			wait += s.Dur
		}
	}
	return work, wait
}

func label(state string, short bool) string {
	if short {
		return shortName[state]
	}
	if n, ok := longName[state]; ok {
		return n
	}
	return state
}

// FlowIndex is the position of a task on the main line: a blocked task stays
// where it was blocked. -1 before the first event or when cancelled.
func FlowIndex(t Task) int {
	s := t.State
	if s == notes.Blocked {
		s = t.BeforeBlocked
	}
	for i, f := range Flow {
		if f == s {
			return i
		}
	}
	return -1
}

// IsActive reports whether the task is in execution: the agent or the
// specialist works on it now (executing, evaluating, internal acceptance).
func IsActive(t Task) bool {
	switch t.State {
	case notes.Executing, notes.Evaluating, notes.InternalAcceptance:
		return true
	}
	return false
}

// Working reports whether the agent made a call on the task recently and
// its session has not ended.
func Working(a Activity, now time.Time) bool {
	if a.Ended && len(a.Running) == 0 {
		return false
	}
	return len(a.Running) > 0 || (!a.LastAt.IsZero() && now.Sub(a.LastAt) <= idleAfter)
}

// Outside reports a task with no HDF note: work on it, if any, was done
// outside HDF, and only the tracker's status says where it is.
func Outside(t Task) bool {
	return t.State == ""
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// Rank orders tasks: active with the agent working, other active, delivery
// and verdict, blocked, ready, planning, the rest, and last the tasks
// outside HDF.
func Rank(t Task, a Activity, now time.Time) int {
	switch {
	case Outside(t):
		return 7
	case IsActive(t) && Working(a, now):
		return 0
	case IsActive(t):
		return 1
	}
	switch t.State {
	case notes.AwaitingReview:
		return 1
	case notes.Delivery, notes.Verdict:
		return 2
	case notes.Blocked:
		return 3
	case notes.Ready:
		return 4
	case notes.Planning:
		return 5
	}
	return 6
}

// SortTasks orders the tasks by who they wait for (Group), then by Rank
// (stable within each).
func SortTasks(ts []Task, act map[string]Activity, now time.Time) {
	sort.SliceStable(ts, func(i, j int) bool {
		gi, gj := Group(ts[i], act[ts[i].Ticket], now), Group(ts[j], act[ts[j].Ticket], now)
		if gi != gj {
			return gi < gj
		}
		return Rank(ts[i], act[ts[i].Ticket], now) < Rank(ts[j], act[ts[j].Ticket], now)
	})
}

// Theme holds the styles. With NO_COLOR every style is plain: the view never
// depends on color alone (each state also has its own symbol).
type Theme struct {
	Title, Dim, OK, Warn, Bad, Accent, Done, Active lipgloss.Style
	Color                                           bool
	Cats                                            map[string]lipgloss.Style // one color per activity category
}

// NewTheme returns the colored theme, or the plain one.
func NewTheme(color bool) Theme {
	s := lipgloss.NewStyle()
	if !color {
		return Theme{s, s, s, s, s, s, s, s, false, nil}
	}
	return Theme{
		Title:  s.Bold(true),
		Dim:    s.Foreground(lipgloss.Color("8")),
		OK:     s.Foreground(lipgloss.Color("2")),
		Warn:   s.Foreground(lipgloss.Color("3")),
		Bad:    s.Foreground(lipgloss.Color("1")).Bold(true),
		Accent: s.Foreground(lipgloss.Color("6")).Bold(true),
		Done:   s.Foreground(lipgloss.Color("4")),
		Active: s.Foreground(lipgloss.Color("5")).Bold(true),
		Color:  true,
		Cats: map[string]lipgloss.Style{
			"edit": s.Foreground(lipgloss.Color("4")), "test": s.Foreground(lipgloss.Color("2")),
			"build": s.Foreground(lipgloss.Color("3")), "browser": s.Foreground(lipgloss.Color("5")),
			"git": s.Foreground(lipgloss.Color("6")), "read": s.Foreground(lipgloss.Color("7")),
			"subagent": s.Foreground(lipgloss.Color("13")), "http": s.Foreground(lipgloss.Color("14")),
		},
	}
}

var spinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// Spin is the spinner frame for a frame count (still when animation is off).
func Spin(frame int, anim bool) string {
	if !anim {
		return "•"
	}
	return spinner[frame%len(spinner)]
}

// Pipeline draws the main line of a task: a label row and a track. pos is the
// animated position of the head (a float index on Flow).
func Pipeline(t Task, pos float64, frame, width int, anim bool, th Theme) string {
	cur := FlowIndex(t)
	n := len(Flow)
	seg := (width - 2) / (n - 1)
	if seg < 4 {
		return "  " + MiniPipeline(t, th) + "  " + StateText(t, th)
	}
	short := seg < 11
	total := seg*(n-1) + 1
	blocked := t.State == notes.Blocked

	// Labels, centered on their node; one that would overlap the previous is
	// left out, except the current one.
	lab := make([]rune, total)
	for i := range lab {
		lab[i] = ' '
	}
	last := -1
	type span struct{ from, to int }
	var cur0 span
	for i, f := range Flow {
		l := []rune(label(f, short))
		at := i*seg - len(l)/2
		if at < 0 {
			at = 0
		}
		if at+len(l) > len(lab) {
			at = len(lab) - len(l)
		}
		if at <= last && i != cur {
			continue
		}
		copy(lab[at:], l)
		last = at + len(l)
		if i == cur {
			cur0 = span{at, at + len(l)}
		}
	}
	labels := strings.TrimRight(string(lab), " ")
	if cur >= 0 && cur0.to <= len([]rune(labels)) {
		r := []rune(labels)
		st := th.Accent
		if blocked {
			st = th.Bad
		}
		labels = th.Dim.Render(string(r[:cur0.from])) + st.Render(string(r[cur0.from:cur0.to])) + th.Dim.Render(string(r[cur0.to:]))
	} else {
		labels = th.Dim.Render(labels)
	}

	fill := pos * float64(seg)
	var b strings.Builder
	for x := 0; x < total; x++ {
		if x%seg == 0 {
			i := x / seg
			switch {
			case i < cur || (i == cur && t.State == notes.Closure):
				b.WriteString(th.Done.Render("●"))
			case i == cur && blocked:
				if anim && frame%10 >= 5 {
					b.WriteString(th.Dim.Render("✖"))
				} else {
					b.WriteString(th.Bad.Render("✖"))
				}
			case i == cur:
				if anim && frame%8 >= 4 {
					b.WriteString(th.Accent.Render("◎"))
				} else {
					b.WriteString(th.Accent.Render("◉"))
				}
			default:
				b.WriteString(th.Dim.Render("○"))
			}
			continue
		}
		i := x / seg
		switch {
		case float64(x) < fill:
			b.WriteString(th.Done.Render("━"))
		case i == cur && !blocked && t.State != notes.Closure:
			// The segment after the current node: work in progress.
			off := x - i*seg
			if anim && (frame/2)%(seg-1)+1 == off {
				b.WriteString(th.Accent.Render("≋"))
			} else {
				b.WriteString(th.Dim.Render("┄"))
			}
		default:
			b.WriteString(th.Dim.Render("╌"))
		}
	}
	return "  " + labels + "\n  " + b.String()
}

// MiniPipeline is the one-line form: one symbol per step.
func MiniPipeline(t Task, th Theme) string {
	cur := FlowIndex(t)
	var b strings.Builder
	for i := range Flow {
		switch {
		case i < cur:
			b.WriteString(th.Done.Render("●"))
		case i == cur && t.State == notes.Blocked:
			b.WriteString(th.Bad.Render("✖"))
		case i == cur:
			b.WriteString(th.Accent.Render("◉"))
		default:
			b.WriteString(th.Dim.Render("○"))
		}
	}
	return b.String()
}

// StateText names the state, with the reason when blocked.
func StateText(t Task, th Theme) string {
	switch t.State {
	case "":
		return th.Dim.Render("outside HDF · tracker: " + orDash(t.Status))
	case notes.Blocked:
		s := "blocked in " + label(t.BeforeBlocked, false)
		if t.Reason != "" {
			s += " · " + t.Reason
		}
		return th.Bad.Render("✖ " + s)
	}
	return th.Accent.Render(label(t.State, false))
}

// StateTime is the time spent in one state over all its visits.
type StateTime struct {
	State  string
	Dur    time.Duration
	Visits int
	Open   bool
}

// TimeInStates sums the intervals by state, in the order first entered.
func TimeInStates(t Task, now time.Time) []StateTime {
	var out []StateTime
	at := map[string]int{}
	for _, iv := range t.Intervals {
		end, open := iv.End, iv.End.IsZero()
		if open {
			end = now
		}
		i, ok := at[iv.State]
		if !ok {
			i = len(out)
			at[iv.State] = i
			out = append(out, StateTime{State: iv.State})
		}
		out[i].Dur += end.Sub(iv.Start)
		out[i].Visits++
		out[i].Open = out[i].Open || open
	}
	return out
}

// idleAfter is how long without a tool call the agent counts as idle.
const idleAfter = 10 * time.Minute

// Bars draws the time spent in each state, relative to the longest.
func Bars(t Task, a Activity, now time.Time, frame, width int, anim bool, th Theme) string {
	sts := TimeInStates(t, now)
	if len(sts) == 0 {
		return ""
	}
	// The scale comes from the work states, so a long wait (a delivery that
	// waits days for the client) does not shrink the work bars. A wait
	// longer than the scale fills the bar.
	var top, all time.Duration
	for _, s := range sts {
		all = max(all, s.Dur)
		if slices.Contains(workStates, s.State) {
			top = max(top, s.Dur)
		}
	}
	if top == 0 {
		top = all
	}
	bw := min(28, width-40)
	if bw < 6 {
		bw = 6
	}
	var b strings.Builder
	b.WriteString("  " + th.Title.Render("Time in each step") + "\n")
	for _, s := range sts {
		n := int(math.Round(float64(bw) * float64(s.Dur) / float64(max(top, time.Second))))
		n = min(max(n, 1), bw)
		who, waiting := waitsFor[s.State]
		if t.Internal && s.State == notes.Delivery {
			who = "specialist"
		}
		st := th.Done
		switch {
		case s.State == notes.Blocked:
			st = th.Bad
		case waiting:
			st = th.Dim
		case s.Open:
			st = th.Accent
		}
		// Waiting bars use another glyph, so they read apart without color.
		glyph := "█"
		if waiting {
			glyph = "▒"
		}
		bar := st.Render(strings.Repeat(glyph, n)) + th.Dim.Render(strings.Repeat("░", bw-n))
		line := fmt.Sprintf("  %-11s %s %7s", label(s.State, false), bar, Dur(s.Dur))
		if s.Visits > 1 {
			line += th.Dim.Render(fmt.Sprintf("  ×%d", s.Visits))
		}
		if waiting && !s.Open {
			line += th.Dim.Render("  waited for " + who)
		}
		if s.Open {
			line += "  " + st.Render(Spin(frame, anim))
			switch {
			case s.State == notes.Blocked:
				line += th.Bad.Render(" waiting for unblock")
			case waiting:
				line += th.Dim.Render(" waiting for " + who)
			case s.State == notes.Executing || s.State == notes.Evaluating:
				if a.LastAt.IsZero() {
					line += th.Warn.Render(" no agent activity yet")
				} else if idle := now.Sub(a.LastAt); idle > idleAfter {
					line += th.Warn.Render(" agent idle for " + Dur(idle))
				} else {
					line += th.OK.Render(" agent working")
				}
			default:
				line += th.Dim.Render(" in progress")
			}
		}
		b.WriteString(ansi.Truncate(line, width, "…") + "\n")
	}
	work, wait := Split(sts)
	b.WriteString(ansi.Truncate("  "+th.OK.Render("work "+Dur(work))+th.Dim.Render(" · waiting "+Dur(wait)), width, "…"))
	return b.String()
}

var sparks = []rune("▁▂▃▄▅▆▇█")

// Spark draws calls per minute; an empty minute is a dot.
func Spark(per [Minutes]int, th Theme) string {
	top := 0
	for _, v := range per {
		top = max(top, v)
	}
	var b strings.Builder
	for _, v := range per {
		if v == 0 {
			b.WriteString(th.Dim.Render("·"))
			continue
		}
		i := (v*len(sparks) - 1) / max(top, 1)
		b.WriteString(th.Accent.Render(string(sparks[min(i, len(sparks)-1)])))
	}
	return b.String()
}

// ActivityPanel draws what the agent does: the running call, the counters
// and the last finished calls.
func ActivityPanel(a Activity, tz *time.Location, now time.Time, frame, width int, anim bool, th Theme) string {
	if a.LastAt.IsZero() {
		return "  " + th.Dim.Render("No agent activity recorded for this task.")
	}
	fn := a.Fn
	if fn == "" {
		fn = "agent"
	}
	var b strings.Builder
	head := "  " + th.Title.Render("Agent work on this task") + th.Dim.Render(" · "+fn) + "  " + Spark(a.PerMinute, th)
	if ansi.StringWidth(head)+18 <= width {
		head += th.Dim.Render(" calls/min, 30 min")
	}
	b.WriteString(ansi.Truncate(head, width, "") + "\n")
	if len(a.Running) > 0 {
		for _, s := range a.Running {
			b.WriteString("  " + th.Accent.Render(Spin(frame, anim)+" "+stepName(s)) + th.Dim.Render("  running "+Dur(now.Sub(s.At))) + "\n")
		}
	} else {
		b.WriteString("  " + th.Dim.Render("last call "+Dur(now.Sub(a.LastAt))+" ago") + "\n")
	}
	counters := fmt.Sprintf("  Calls %d · errors %s · subagents %d · busy %s", a.Tools, errText(a.Errors, th), a.Subagents, Dur(a.Busy))
	if a.Tokens.Total() > 0 {
		counters += fmt.Sprintf(" · tokens %s (in %s, out %s, cache %s) · %d session(s)",
			Num(a.Tokens.Total()), Num(a.Tokens.In), Num(a.Tokens.Out), Num(a.Tokens.CacheRead+a.Tokens.CacheWrite), a.Sessions)
	}
	b.WriteString(ansi.Truncate(counters, width, "…") + "\n")
	for _, s := range a.Recent {
		mark := th.OK.Render("✓")
		if !s.OK {
			mark = th.Bad.Render("✗")
		}
		b.WriteString(fmt.Sprintf("  %s %s %-28s %s\n", th.Dim.Render(s.At.In(tz).Format("15:04:05")), mark, ansi.Truncate(stepName(s), 28, "…"), th.Dim.Render(fmt.Sprintf("%7s", Dur(s.Dur)))))
	}
	return strings.TrimRight(b.String(), "\n")
}

func errText(n int, th Theme) string {
	if n == 0 {
		return "0"
	}
	return th.Bad.Render(fmt.Sprint(n))
}

func stepName(s Step) string {
	tool := s.Tool
	if strings.HasPrefix(tool, "mcp__") {
		parts := strings.Split(tool, "__")
		tool = parts[len(parts)-1]
	}
	out := tool
	if s.Cat != "" && s.Cat != strings.ToLower(tool) {
		out += " · " + s.Cat
	}
	if s.Area != "" {
		out += " · " + s.Area
	}
	if s.Agent != "" {
		out += " (" + s.Agent + ")"
	}
	return out
}

// WIP is the HP of the tasks that count against the WIP limit.
func WIP(ts []Task, blockedCounts bool) int {
	sum := 0
	for _, t := range ts {
		switch t.State {
		case notes.Executing, notes.Evaluating, notes.AwaitingReview, notes.InternalAcceptance:
			sum += t.HP
		case notes.Blocked:
			if blockedCounts {
				sum += t.HP
			}
		}
	}
	return sum
}

// Gauge draws used of limit as ten cells.
func Gauge(used, limit int, th Theme) string {
	if limit <= 0 {
		return ""
	}
	cells := min(10, int(math.Round(10*float64(used)/float64(limit))))
	st := th.OK
	switch {
	case used > limit:
		st = th.Bad
	case used*10 >= limit*8:
		st = th.Warn
	}
	return "WIP " + st.Render(strings.Repeat("▰", cells)) + th.Dim.Render(strings.Repeat("▱", 10-cells)) + fmt.Sprintf(" %d/%d HP", used, limit)
}

// Dur is a short duration: 45s, 18m, 2h05m, 1d3h.
func Dur(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Second:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dd%dh", int(d.Hours())/24, int(d.Hours())%24)
}

// Num is a short count: 950, 18.2k, 1.4M.
func Num(n int64) string {
	switch {
	case n < 1000:
		return fmt.Sprint(n)
	case n < 1_000_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprintf("%.1fM", float64(n)/1e6)
}

// Waiting names who the task waits for when the evaluator recorded its
// result, or when the agent session ended while the task is still in an
// agent state; empty otherwise.
func Waiting(t Task, a Activity) string {
	if t.State == notes.AwaitingReview {
		return "EVALUATED PASS · WAITING FOR REVIEW"
	}
	if t.State == notes.Evaluating && t.Result != "" && len(a.Running) == 0 {
		return "EVALUATED " + strings.ToUpper(t.Result) + " · WAITING FOR THE SPECIALIST"
	}
	if !a.Ended || len(a.Running) > 0 {
		return ""
	}
	switch t.State {
	case notes.Evaluating:
		return "WAITING FOR THE SPECIALIST"
	case notes.Executing:
		return "AGENT STOPPED"
	}
	return ""
}
