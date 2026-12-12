package watch

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/Avanxo-Technology/hdf/cli/internal/notes"
)

// The Agents view draws HDF as an orchestration: the specialist on top, the
// agent functions under it in flow order (planner, generator, evaluator),
// each as a row with its state, tasks, running call and counters, and its
// subagents as branches. The work of a task counts for the function its
// activity names (Activity.Fn).

// merged folds the activity of several tasks into one; steps keep their
// ticket, and calls of the main session take the function's name as agent
// (one timeline lane per function).
func merged(ts []Task, act map[string]Activity, keep func(Activity) bool) Activity {
	var out Activity
	out.CatBusy = map[string]time.Duration{}
	for _, t := range ts {
		a := act[t.Ticket]
		if a.LastAt.IsZero() || !keep(a) {
			continue
		}
		tag := func(ss []Step) []Step {
			c := make([]Step, len(ss))
			for i, s := range ss {
				s.Ticket = t.Ticket
				if s.Agent == "" {
					s.Agent = a.Fn
				}
				c[i] = s
			}
			return c
		}
		if a.LastAt.After(out.LastAt) {
			out.LastAt, out.Fn = a.LastAt, a.Fn
		}
		out.Running = append(out.Running, tag(a.Running)...)
		out.Recent = append(out.Recent, tag(a.Recent)...)
		out.Window = append(out.Window, tag(a.Window)...)
		out.Subs = append(out.Subs, tag(a.Subs)...)
		out.Tools += a.Tools
		out.Errors += a.Errors
		out.Subagents += a.Subagents
		out.Busy += a.Busy
		out.Sessions += a.Sessions
		out.Tokens.In += a.Tokens.In
		out.Tokens.Out += a.Tokens.Out
		out.Tokens.CacheRead += a.Tokens.CacheRead
		out.Tokens.CacheWrite += a.Tokens.CacheWrite
		for i, v := range a.PerMinute {
			out.PerMinute[i] += v
		}
		for c, d := range a.CatBusy {
			out.CatBusy[c] += d
		}
	}
	sort.SliceStable(out.Recent, func(i, j int) bool { return out.Recent[i].At.After(out.Recent[j].At) })
	sort.SliceStable(out.Window, func(i, j int) bool { return out.Window[i].At.Before(out.Window[j].At) })
	return out
}

// Orchestra draws the orchestration table. Narrow screens get the same tree
// without the counter columns.
func Orchestra(ts []Task, act map[string]Activity, now time.Time, frame, width int, anim bool, th Theme) []string {
	bs := boxes(ts, act, now)
	all := merged(ts, act, func(Activity) bool { return true })

	// Head: one line on the whole team.
	working, subs, waiting := 0, len(all.Subs), 0
	for _, b := range bs {
		if b.fn == "specialist" {
			waiting = len(b.tickets)
		} else if b.working {
			working++
		}
	}
	summary := []string{fmt.Sprintf("%d %s working", working, plural(working, "agent", "agents"))}
	if subs > 0 {
		summary = append(summary, fmt.Sprintf("%d %s running", subs, plural(subs, "subagent", "subagents")))
	}
	summary = append(summary, fmt.Sprintf("%d %s for a person", waiting, plural(waiting, "task waits", "tasks wait")))
	if all.Tokens.Total() > 0 {
		summary = append(summary, "tokens "+Num(all.Tokens.Total()))
	}
	out := []string{pad("  "+th.Title.Render("Orchestration"), th.Dim.Render(strings.Join(summary, " · "))+" ", width), ""}

	byTicket := map[string]Task{}
	for _, t := range ts {
		byTicket[t.Ticket] = t
	}
	taskList := func(tickets []string) string {
		var parts []string
		for _, tk := range tickets {
			t := byTicket[tk]
			s := tk + " " + label(t.State, true)
			if t.State == notes.Blocked {
				s = tk + " " + th.Bad.Render("blocked")
			}
			parts = append(parts, s+th.Dim.Render(" "+Dur(inState(t, now))))
		}
		if len(parts) == 0 {
			return th.Dim.Render("—")
		}
		return strings.Join(parts, th.Dim.Render(" · "))
	}

	const (
		whoW    = 18
		statusW = 10
		doingW  = 22
		numW    = 6
		lastW   = 6
	)
	table := width >= 2+whoW+statusW+22+doingW+numW*2+lastW+2*6
	tasksW := 30
	sparkW := 0
	if table {
		rest := width - 2 - whoW - statusW - doingW - numW*2 - lastW - 2*6
		tasksW = min(max(rest-Minutes-2, 22), 40)
		if rest-tasksW-2 >= Minutes {
			sparkW = Minutes
		}
	}
	cell := func(s string, n int) string {
		s = ansi.Truncate(s, n, "…")
		return s + strings.Repeat(" ", max(n-ansi.StringWidth(s), 0))
	}
	right := func(s string, n int) string {
		s = ansi.Truncate(s, n, "…")
		return strings.Repeat(" ", max(n-ansi.StringWidth(s), 0)) + s
	}
	row := func(who, status, tasks, doing, calls, errs, last, spark string) string {
		if !table {
			line := "  " + cell(who, whoW) + "  " + cell(status, statusW) + "  " + tasks
			if doing != "" && ansi.Strip(doing) != "—" {
				line += th.Dim.Render(" · ") + doing
			}
			return ansi.Truncate(line, width, "…")
		}
		line := "  " + cell(who, whoW) + "  " + cell(status, statusW) + "  " + cell(tasks, tasksW) + "  " + cell(doing, doingW) +
			"  " + right(calls, numW) + "  " + right(errs, numW) + "  " + right(last, lastW)
		if sparkW > 0 {
			line += "  " + spark
		}
		return ansi.Truncate(line, width, "…")
	}
	if table {
		h := row("Who", "Status", "Tasks", "Doing now", "Calls", "Errors", "Last", "")
		if sparkW > 0 {
			h += "  Calls per minute, 30 min"
		}
		out = append(out, th.Dim.Render(ansi.Truncate(h, width, "")))
	}

	for _, b := range bs {
		name := fnTitle(b.fn)
		a := merged(ts, act, func(a Activity) bool { return a.Fn == b.fn })
		if b.fn == "specialist" {
			status := th.Dim.Render("nothing")
			who := th.Dim.Render("○ " + name)
			if len(b.tickets) > 0 {
				status = th.Warn.Render(fmt.Sprintf("%d waiting", len(b.tickets)))
				who = th.Warn.Render("● " + name)
			}
			out = append(out, row(who, status, taskList(b.tickets), th.Dim.Render("a person · acts in the tracker"), "", "", "", ""))
			continue
		}
		branch := "├─▶ "
		mark, st, status := "○", th.Dim, th.Dim.Render("idle")
		switch {
		case b.working:
			mark, st, status = Spin(frame, anim), th.Active, th.Active.Render("working")
		case len(b.tickets) > 0:
			mark, st, status = "◉", th.Accent, th.Accent.Render("holding")
		}
		doing := th.Dim.Render("—")
		if len(a.Running) > 0 {
			r := a.Running[0]
			doing = th.Active.Render(callName(r)) + th.Dim.Render(" "+Dur(now.Sub(r.At)))
		}
		calls, errs, last := "—", "—", "—"
		if !a.LastAt.IsZero() {
			calls, errs, last = fmt.Sprint(a.Tools), fmt.Sprint(a.Errors), Dur(now.Sub(a.LastAt))
			if a.Errors > 0 {
				errs = th.Bad.Render(errs)
			}
		}
		spark := ""
		if sparkW > 0 {
			spark = Spark(a.PerMinute, th)
		}
		out = append(out, th.Dim.Render("  │"))
		out = append(out, row(th.Dim.Render(branch)+st.Render(mark+" "+name), status, taskList(b.tickets), doing, calls, errs, last, spark))
		for j, s := range a.Subs {
			twig := "├─ "
			if j == len(a.Subs)-1 {
				twig = "└─ "
			}
			what := th.Dim.Render("subagent on " + s.Ticket)
			out = append(out, row(th.Dim.Render("│    "+twig)+th.Active.Render(Spin(frame, anim)+" "+s.Agent), th.Active.Render("running"), what, th.Dim.Render("for "+Dur(now.Sub(s.At))), "", "", "", ""))
		}
	}

	// The way back: work the evaluator or the specialist returned.
	var back []string
	for _, t := range ts {
		if t.Rejections > 0 {
			back = append(back, fmt.Sprintf("%s %d×", t.Ticket, t.Rejections))
		}
	}
	out = append(out, th.Dim.Render("  │"))
	if len(back) > 0 {
		out = append(out, ansi.Truncate("  "+th.Dim.Render("└─◀ ")+th.Warn.Render("Sent back to the Generator: ")+strings.Join(back, th.Dim.Render(" · ")), width, "…"))
	} else {
		out = append(out, "  "+th.Dim.Render("└─◀ Nothing sent back"))
	}
	return out
}

// callName names a call without its agent: the agent has its own column.
func callName(s Step) string {
	s.Agent = ""
	return stepName(s)
}

// RecentCalls is the last calls of every agent, newest first, with the task.
func RecentCalls(a Activity, tz *time.Location, now time.Time, n, width int, th Theme) []string {
	if len(a.Recent) == 0 {
		return nil
	}
	out := []string{"  " + th.Title.Render("Last calls, all agents")}
	for i, s := range a.Recent {
		if i == n {
			break
		}
		mark := th.OK.Render("✓")
		if !s.OK {
			mark = th.Bad.Render("✗")
		}
		line := fmt.Sprintf("  %s %s %-8s %-12s %-30s %s", th.Dim.Render(s.At.In(tz).Format("15:04:05")), mark, s.Ticket,
			ansi.Truncate(s.Agent, 12, "…"), ansi.Truncate(callName(s), 30, "…"), th.Dim.Render(fmt.Sprintf("%7s", Dur(s.Dur))))
		out = append(out, ansi.Truncate(line, width, "…"))
	}
	return out
}

// agentsBody is the Agents view: the orchestration, then the timeline of
// every agent, where their time went and the last calls.
func (m *Model) agentsBody(w, h int) []string {
	th := m.th
	all := merged(m.tasks, m.act, func(Activity) bool { return true })
	secs := []section{{prio: 0, lines: Orchestra(m.tasks, m.act, m.now, m.frame, w, m.o.Anim, th)}}
	// The selected task stays in view here too, so ↑↓ still shows something.
	if t, a, ok := m.selected(); ok {
		secs = append(secs, section{prio: 4, lines: []string{"",
			ansi.Truncate("  "+th.Title.Render("Selected  ")+th.Title.Render(t.Ticket)+"  "+m.nowText(t, a), w, "…")}})
	}
	if all.LastAt.IsZero() {
		secs = append(secs, sec(1, "  "+th.Dim.Render("No agent activity recorded on this machine yet.")))
		return fit(secs, h)
	}
	if tl := Timeline(all, m.now, m.frame, w, m.o.Anim, th); tl != "" {
		secs = append(secs, sec(1, tl))
	}
	mix := strings.Split(Mix(MixShares(all), w, th), "\n")
	if len(mix) > 0 {
		mix[0] = "  " + th.Title.Render("Where the agents' time went")
	}
	secs = append(secs, section{prio: 3, lines: mix})
	secs = append(secs, section{prio: 2, lines: RecentCalls(all, m.o.TZ, m.now, RecentMax, w, th)})
	return fit(secs, h)
}
