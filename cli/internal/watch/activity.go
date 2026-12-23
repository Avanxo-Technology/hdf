// Package watch implements `hdf watch`: a live view, in the terminal, of the
// HDF state of each open task and of what the agent is doing on it.
//
// Two sources feed it. A Source (the tracker, through its adapter) gives the tasks and
// their HDF states. The agent's activity comes from the JSON lines that the
// hdf-tools plugin's activity hook writes (plugins/hdf-tools/telemetry/ACTIVITY.md).
package watch

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

// ActivityEvent is one line of an activity file. It holds metadata only: a
// category and a folder, never a command, a path to a file or its content.
type ActivityEvent struct {
	TS      float64 `json:"ts"` // Unix seconds
	Ev      string  `json:"ev"` // pre, post, fail, sub_start, sub_stop, stop
	Fn      string  `json:"fn"`
	Session string  `json:"session"`
	ID      string  `json:"id"`
	Tool    string  `json:"tool"`
	Cat     string  `json:"cat"`
	Area    string  `json:"area"`
	MS      int64   `json:"ms"`
	Agent   string  `json:"agent"`
	Usage   *Usage  `json:"usage"`
}

// Usage is the token count of one agent session, as the stop hook last saw it.
type Usage struct {
	In         int64 `json:"in"`
	Out        int64 `json:"out"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
}

// Total is every token the session used.
func (u Usage) Total() int64 { return u.In + u.Out + u.CacheRead + u.CacheWrite }

// Step is one tool call.
type Step struct {
	Ticket string // set when steps of several tasks are merged
	At     time.Time
	Tool   string
	Cat    string
	Area   string
	Agent  string
	Dur    time.Duration
	OK     bool
}

// Minutes is the length of the activity histogram.
const Minutes = 30

// Activity sums up what the agents did on one task.
type Activity struct {
	Fn        string
	LastAt    time.Time
	Running   []Step // started and not finished (newest first)
	Recent    []Step // finished (newest first, at most RecentMax)
	Tools     int
	Errors    int
	Subagents int
	Busy      time.Duration // sum of tool durations
	PerMinute [Minutes]int  // tool calls per minute, the last one is now
	Tokens    Usage
	Sessions  int
	Window    []Step                   // finished calls of the last Minutes, oldest first
	CatBusy   map[string]time.Duration // tool time by category, whole task
	Subs      []Step                   // subagents started and not stopped (Agent, At)
	// Ended: the latest session ended its turn or exited (stop or end) and
	// started no call after it. The agent waits for a person.
	Ended bool
}

// RecentMax is how many finished steps Activity keeps.
const RecentMax = 6

// stale is how long a started tool counts as running without its end: a
// session killed in the middle of a call never writes the end.
const stale = 15 * time.Minute

// Summarize folds activity events into an Activity, as seen at now.
func Summarize(evs []ActivityEvent, now time.Time) Activity {
	// Async hooks may append out of order.
	evs = append([]ActivityEvent(nil), evs...)
	sort.SliceStable(evs, func(i, j int) bool { return evs[i].TS < evs[j].TS })
	var a Activity
	type openStep struct {
		Step
		session string
	}
	open := map[string]openStep{}
	subs := map[string]Step{}
	a.CatBusy = map[string]time.Duration{}
	sessions := map[string]Usage{}
	ended := map[string]bool{}
	last := ""
	for _, e := range evs {
		at := unix(e.TS)
		if at.After(a.LastAt) {
			a.LastAt = at
		}
		if e.Fn != "" {
			a.Fn = e.Fn
		}
		if e.Session != "" {
			if _, ok := sessions[e.Session]; !ok {
				sessions[e.Session] = Usage{}
			}
		}
		switch e.Ev {
		case "pre":
			ended[e.Session], last = false, e.Session
			if e.ID != "" {
				open[e.ID] = openStep{Step{At: at, Tool: e.Tool, Cat: e.Cat, Area: e.Area, Agent: e.Agent}, e.Session}
			}
		case "post", "fail":
			delete(open, e.ID)
			s := Step{At: at, Tool: e.Tool, Cat: e.Cat, Area: e.Area, Agent: e.Agent, Dur: time.Duration(e.MS) * time.Millisecond, OK: e.Ev == "post"}
			a.Tools++
			if !s.OK {
				a.Errors++
			}
			a.Busy += s.Dur
			a.CatBusy[catOf(s)] += s.Dur
			a.Recent = append(a.Recent, s)
			if now.Sub(at) < Minutes*time.Minute {
				a.Window = append(a.Window, s)
			}
			if ago := now.Sub(at); ago >= 0 {
				if i := Minutes - 1 - int(ago/time.Minute); i >= 0 {
					a.PerMinute[i]++
				}
			}
		case "sub_start":
			a.Subagents++
			if e.ID != "" {
				subs[e.ID] = Step{At: at, Agent: e.Agent}
			}
		case "sub_stop":
			delete(subs, e.ID)
		case "stop", "end":
			// The turn ended or the session exited: nothing of this session
			// is still running (a call denied before it ran has a start and
			// no end). A late async post of that turn does not reopen it.
			ended[e.Session], last = true, e.Session
			for id, s := range open {
				if s.session == e.Session {
					delete(open, id)
				}
			}
			if e.Usage != nil && e.Session != "" {
				sessions[e.Session] = *e.Usage
			}
		}
	}
	a.Ended = last != "" && ended[last]
	for _, s := range open {
		if now.Sub(s.At) < stale {
			a.Running = append(a.Running, s.Step)
		}
	}
	for _, s := range subs {
		if now.Sub(s.At) < stale {
			a.Subs = append(a.Subs, s)
		}
	}
	sort.Slice(a.Subs, func(i, j int) bool { return a.Subs[i].At.Before(a.Subs[j].At) })
	sort.Slice(a.Running, func(i, j int) bool { return a.Running[i].At.After(a.Running[j].At) })
	sort.SliceStable(a.Recent, func(i, j int) bool { return a.Recent[i].At.After(a.Recent[j].At) })
	if len(a.Recent) > RecentMax {
		a.Recent = a.Recent[:RecentMax]
	}
	for _, u := range sessions {
		a.Tokens.In += u.In
		a.Tokens.Out += u.Out
		a.Tokens.CacheRead += u.CacheRead
		a.Tokens.CacheWrite += u.CacheWrite
	}
	a.Sessions = len(sessions)
	return a
}

// catOf is the category of a step; a tool without one is "other".
func catOf(s Step) string {
	if s.Cat != "" {
		return s.Cat
	}
	return "other"
}

func unix(ts float64) time.Time {
	sec, frac := math.Modf(ts)
	return time.Unix(int64(sec), int64(frac*1e9))
}

// maxRead caps how much of an activity file is read: the view needs the
// recent lines, and a long session must not make each refresh slower.
const maxRead = 2 << 20

// ParseActivity reads activity lines. Lines that do not parse are skipped:
// the file is written by a hook that may be cut off mid-line.
func ParseActivity(r io.Reader) []ActivityEvent {
	var out []ActivityEvent
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var e ActivityEvent
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Ev != "" {
			out = append(out, e)
		}
	}
	return out
}

var ticketRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*-[0-9]+$`)

// ActivityFile is where the hook writes the activity of one task.
func ActivityFile(projectDir, ticket string) (string, bool) {
	if !ticketRE.MatchString(ticket) {
		return "", false
	}
	return filepath.Join(projectDir, ".hdf", "activity", ticket+".jsonl"), true
}

// ReadActivity reads a task's activity: one file per agent environment
// (.hdf/environments/<id>/activity), and the file of the sessions that ran
// outside one.
func ReadActivity(projectDir, ticket string) []ActivityEvent {
	path, ok := ActivityFile(projectDir, ticket)
	if !ok {
		return nil
	}
	out := readActivityFile(path)
	files, _ := filepath.Glob(filepath.Join(projectDir, ".hdf", "environments", "*", "activity", ticket+".jsonl"))
	for _, f := range files {
		out = append(out, readActivityFile(f)...)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TS < out[j].TS })
	return out
}

// readActivityFile reads the last maxRead bytes of one activity file.
func readActivityFile(path string) []ActivityEvent {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > maxRead {
		if _, err := f.Seek(-maxRead, io.SeekEnd); err != nil {
			return nil
		}
		b, _ := io.ReadAll(f)
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:] // drop the partial first line
		}
		return ParseActivity(bytes.NewReader(b))
	}
	return ParseActivity(f)
}
