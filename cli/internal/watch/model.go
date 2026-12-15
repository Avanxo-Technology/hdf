package watch

import (
	"context"
	"errors"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/harmonica"
)

// Options configures the view.
type Options struct {
	Project      string
	Tasks        Source
	Activity     ActivitySource
	TZ           *time.Location
	Every        time.Duration // how often the tracker is read
	WIPLimit     int
	BlockedInWIP bool
	Anim         bool
	Color        bool
	Wall         bool // one project for an office screen: read from a distance, no keys but quit
	// Role, when set, says the active maintainer role and its time left ("" when
	// the host role applies). It is read on every frame: the role expires.
	Role func() string
}

const (
	animFrame = 100 * time.Millisecond
	stillTick = time.Second
)

type (
	tickMsg  time.Time
	loadMsg  struct{}
	tasksMsg struct {
		tasks []Task
		err   error
		at    time.Time
	}
)

// Model is the Bubble Tea model of `hdf watch`.
type Model struct {
	o      Options
	th     Theme
	spring harmonica.Spring

	tasks    []Task             // open tasks, in view order
	closed   []Task             // closed tasks of the plans in progress: points done
	pos, vel map[string]float64 // animated head position of each task
	act      map[string]Activity
	sel      int
	selT     string // the selected ticket: it stays selected when the order changes
	picked   bool   // the person chose a task; until then the selection follows the top one
	frame    int
	view     int                // viewTasks, viewBoard or viewAgents
	mix      map[string]float64 // animated shares of the mix bar (selected task)
	mixVel   map[string]float64
	loading  bool
	loadedAt time.Time
	err      error
	width    int
	height   int
	now      time.Time
}

// New returns the model.
func New(o Options) *Model {
	if o.Every <= 0 {
		o.Every = 30 * time.Second
	}
	return &Model{
		o: o, th: NewTheme(o.Color),
		spring: harmonica.NewSpring(harmonica.FPS(10), 5.0, 0.55),
		pos:    map[string]float64{}, vel: map[string]float64{}, act: map[string]Activity{},
		mix: map[string]float64{}, mixVel: map[string]float64{},
		width: 100, height: 40, now: time.Now(), loading: true,
	}
}

func (m *Model) load() tea.Cmd {
	src := m.o.Tasks
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		ts, err := src.Tasks(ctx)
		return tasksMsg{ts, err, time.Now()}
	}
}

func (m *Model) tick() tea.Cmd {
	d := stillTick
	if m.o.Anim {
		d = animFrame
	}
	return tea.Tick(d, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd { return tea.Batch(m.load(), m.tick()) }

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyPressMsg:
		switch msg.String() {
		case "q", "ctrl+c", "esc":
			return m, tea.Quit
		case "up", "k":
			if m.sel > 0 {
				m.sel--
				m.selT, m.picked = m.tasks[m.sel].Ticket, true
			}
		case "down", "j":
			if m.sel < len(m.tasks)-1 {
				m.sel++
				m.selT, m.picked = m.tasks[m.sel].Ticket, true
			}
		case "left", "h":
			m.stepTo(-1)
		case "right", "l":
			m.stepTo(+1)
		case "a":
			m.o.Anim = !m.o.Anim
		case "tab":
			m.view = (m.view + 1) % viewCount
		case "shift+tab":
			m.view = (m.view + viewCount - 1) % viewCount
		case "1":
			m.view = viewTasks
		case "2":
			m.view = viewBoard
		case "3":
			m.view = viewAgents
		case "r":
			if !m.loading {
				m.loading = true
				return m, m.load()
			}
		}
	case tasksMsg:
		m.loading = false
		m.err = msg.err
		if msg.err == nil {
			m.tasks, m.closed = nil, nil
			for _, t := range msg.tasks {
				if t.Closed {
					m.closed = append(m.closed, t)
				} else {
					m.tasks = append(m.tasks, t)
				}
			}
			m.loadedAt = msg.at
			m.readActivity()
			m.reorder()
			for _, t := range m.tasks {
				if _, ok := m.pos[t.Ticket]; !ok && !m.o.Anim {
					m.pos[t.Ticket] = float64(max(FlowIndex(t), 0))
				}
			}
		}
		return m, tea.Tick(m.o.Every, func(time.Time) tea.Msg { return loadMsg{} })
	case loadMsg:
		if !m.loading {
			m.loading = true
			return m, m.load()
		}
	case tickMsg:
		m.now = time.Time(msg)
		m.frame++
		// Activity files are local and small: read them once a second.
		if !m.o.Anim || m.frame%10 == 0 || len(m.act) == 0 {
			m.readActivity()
			m.reorder()
		}
		for _, t := range m.tasks {
			target := float64(max(FlowIndex(t), 0))
			if !m.o.Anim {
				m.pos[t.Ticket], m.vel[t.Ticket] = target, 0
				continue
			}
			m.pos[t.Ticket], m.vel[t.Ticket] = m.spring.Update(m.pos[t.Ticket], m.vel[t.Ticket], target)
		}
		m.stepMix()
		return m, m.tick()
	}
	return m, nil
}

// stepTo selects a task in the nearest step before (dir -1) or after
// (dir +1) the selected one: left and right on the board.
func (m *Model) stepTo(dir int) {
	if m.sel >= len(m.tasks) {
		return
	}
	cur := column(m.tasks[m.sel])
	best, bestCol := -1, 0
	for i, t := range m.tasks {
		c := column(t)
		if (c-cur)*dir <= 0 {
			continue
		}
		if best < 0 || (c-bestCol)*dir < 0 {
			best, bestCol = i, c
		}
	}
	if best >= 0 {
		m.sel = best
		m.selT, m.picked = m.tasks[best].Ticket, true
	}
}

// stepMix moves the mix bar of the selected task toward its shares.
func (m *Model) stepMix() {
	target := map[string]float64{}
	if m.sel < len(m.tasks) {
		target = MixShares(m.act[m.tasks[m.sel].Ticket])
	}
	for c := range m.mix {
		if _, ok := target[c]; !ok {
			target[c] = 0
		}
	}
	for c, f := range target {
		if !m.o.Anim {
			m.mix[c], m.mixVel[c] = f, 0
			continue
		}
		m.mix[c], m.mixVel[c] = m.spring.Update(m.mix[c], m.mixVel[c], f)
		if m.mix[c] < 0 {
			m.mix[c] = 0
		}
	}
}

// readActivity reads the local activity of every task.
func (m *Model) readActivity() {
	for _, t := range m.tasks {
		m.act[t.Ticket] = m.o.Activity.Activity(t.Ticket, m.now)
	}
}

// reorder sorts the tasks, active first, and keeps the selected ticket.
func (m *Model) reorder() {
	SortTasks(m.tasks, m.act, m.now)
	m.sel = 0
	if !m.picked {
		m.selT = ""
	}
	for i, t := range m.tasks {
		if t.Ticket == m.selT {
			m.sel = i
			break
		}
	}
	if len(m.tasks) > 0 {
		m.selT = m.tasks[m.sel].Ticket
	}
}

// Run starts the full-screen view.
func Run(ctx context.Context, o Options) error {
	p := tea.NewProgram(New(o), tea.WithContext(ctx))
	_, err := p.Run()
	if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
		return nil
	}
	return err
}
