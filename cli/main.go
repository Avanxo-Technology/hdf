// Command hdf sets up agent environments for HDF projects and keeps the HDF
// state machine of tracker tasks. See README.md.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"time"
	_ "time/tzdata" // America/Bogota on machines without a zoneinfo database

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
	"github.com/Avanxo-Technology/hdf/cli/internal/engine"
	"github.com/Avanxo-Technology/hdf/cli/internal/infra"
	"github.com/Avanxo-Technology/hdf/cli/internal/notes"
	"github.com/Avanxo-Technology/hdf/cli/internal/org"
	"github.com/Avanxo-Technology/hdf/cli/internal/pack"
	"github.com/Avanxo-Technology/hdf/cli/internal/sys"
	"github.com/Avanxo-Technology/hdf/cli/internal/task"
	"github.com/Avanxo-Technology/hdf/cli/internal/watch"
	"github.com/Avanxo-Technology/hdf/cli/tracker"
	"github.com/charmbracelet/x/term"
)

var version = "dev"

const usage = `hdf: agent environments and task telemetry for HDF projects

  hdf doctor [--dir .]               check this machine for HDF, and the project in --dir
  hdf org add URL                    add your organization's pack (its profile, plugins and tracker adapters)
  hdf org update [NAME] | list | remove NAME
  hdf org dist [--dir .] [--source CLI] OUT  build a pack's adapters for its hdf-dist branch (the pack's CI)
  hdf infra up|down|status           shared agent infrastructure (Mongo, Redis, network hdf-agents)

  hdf project init   [flags]         set up the project's agent environment (its stack: project.stack, e.g. gosite)
  hdf project check  [--dir .]       report what keeps the agent from starting (init and agent up run it)
  hdf project keys   [--dir .] [--all]  add or change the agent's keys (asks at the terminal)
  hdf project seed   [flags]         load test data into the project's agent database
  hdf project remove [flags]         take the project out of the agent infrastructure

  hdf agent up|down|status|shell     run the project's agent container (.devcontainer/compose.yml)
  hdf agent login                    sign the agent's Claude Code in to a Claude subscription (agent_auth: session)

  hdf task list                      open tasks of the project, with their HDF state
  hdf task show  TICKET              state, HP and time in each state (America/Bogota)
  hdf task use   TICKET              choose the task to work on
  hdf task current | clear           show or forget the chosen task
  hdf task move  [TICKET] STATE      record a transition (internal note) and move the tracker
  hdf task verdict [TICKET]          evaluator only: record pass or fail; pass moves to awaiting_review
  hdf task check TICKET              report notes that were not used
  hdf task guard                     exit 2 when no task is chosen (for hooks)

  hdf watch [--demo] [--no-anim]     live view of the open tasks and what the agent does

  hdf version

Run a command with -h for its flags.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	code, err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "hdf:", err)
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}

func run(ctx context.Context, args []string, out, errOut io.Writer) (int, error) {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(out, usage)
		return 0, nil
	}
	switch args[0] {
	case "version":
		fmt.Fprintln(out, version)
		return 0, nil
	case "doctor":
		return code(runDoctor(ctx, args[1:], out))
	case "org":
		return code(runOrg(ctx, args[1:], out))
	case "infra":
		return code(runInfra(ctx, args[1:], out))
	case "project":
		return code(runProject(ctx, args[1:], out))
	case "agent":
		return code(runAgent(ctx, args[1:], out, errOut))
	case "task":
		return runTask(ctx, args[1:], out, errOut)
	case "watch":
		return code(runWatch(ctx, args[1:], out))
	}
	fmt.Fprint(errOut, usage)
	return 2, fmt.Errorf("unknown command %q", args[0])
}

func newInfra(out io.Writer) (*infra.Infra, error) {
	names, err := infra.NamesFromEnv()
	if err != nil {
		return nil, err
	}
	e, err := engine.FromEnv()
	if err != nil {
		return nil, err
	}
	return &infra.Infra{R: sys.Exec{}, Dir: config.Dir(), Out: out, Names: &names, Engine: e}, nil
}

func runInfra(ctx context.Context, args []string, out io.Writer) error {
	if len(args) != 1 {
		return errors.New("usage: hdf infra up|down|status")
	}
	in, err := newInfra(out)
	if err != nil {
		return err
	}
	switch args[0] {
	case "up":
		if err := in.Up(ctx); err != nil {
			return err
		}
		fmt.Fprintln(out, "agent infrastructure is up")
		return nil
	case "down":
		return in.Down(ctx)
	case "status":
		if !in.Status(ctx) {
			return errors.New("the agent infrastructure is not fully up: hdf infra up")
		}
		return nil
	}
	return fmt.Errorf("unknown infra command %q", args[0])
}

func newGosite(out io.Writer) (*pack.Gosite, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	in, err := newInfra(out)
	if err != nil {
		return nil, err
	}
	g := &pack.Gosite{R: sys.Exec{}, Infra: in, Names: *in.Names, Out: out, Home: home, Engine: in.Engine}
	if term.IsTerminal(os.Stdin.Fd()) {
		g.Ask = ask(out)
	}
	return g, nil
}

// ask reads one answer from the terminal; a secret is not echoed.
func ask(out io.Writer) func(string, bool) (string, error) {
	in := bufio.NewReader(os.Stdin)
	return func(prompt string, secret bool) (string, error) {
		fmt.Fprint(out, prompt)
		if secret {
			b, err := term.ReadPassword(os.Stdin.Fd())
			fmt.Fprintln(out)
			return string(b), err
		}
		line, err := in.ReadString('\n')
		if errors.Is(err, io.EOF) {
			err = nil
		}
		return strings.TrimRight(line, "\r\n"), err
	}
}

// stacks are the kinds of project hdf sets up (project.stack).
func stacks(out io.Writer) (map[string]pack.Stack, error) {
	g, err := newGosite(out)
	if err != nil {
		return nil, err
	}
	return map[string]pack.Stack{"gosite": g}, nil
}

// checkProject runs the check of the project's stack.
func checkProject(dir string, out io.Writer) error {
	all, err := stacks(out)
	if err != nil {
		return err
	}
	n, _, err := pack.ResolveStack(dir, all)
	if err != nil {
		return err
	}
	return all[n].Check(dir)
}

func runProject(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: hdf project init|check|keys|seed|remove [flags]")
	}
	all, err := stacks(out)
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("hdf project "+args[0], flag.ContinueOnError)
	fs.SetOutput(out)
	dir := fs.String("dir", ".", "project folder")
	name := fs.String("name", "", "project name (default: the checkout's, else meta.name of hdf/profile.yml, else the folder name)")
	// stack resolves the project's stack once the flags are read; init
	// records it in the profile when it came from the folder's files.
	stack := func(record bool) (pack.Stack, error) {
		n, fromProfile, err := pack.ResolveStack(*dir, all)
		if err != nil {
			return nil, err
		}
		if record && !fromProfile {
			if err := config.RecordStack(*dir, n); err != nil {
				return nil, err
			}
			fmt.Fprintf(out, "profile: project.stack: %s recorded in hdf/profile.yml (commit it with the .devcontainer/ files)\n", n)
		}
		return all[n], nil
	}
	switch args[0] {
	case "init":
		var o pack.InitOptions
		fs.StringVar(&o.KeyPrefix, "key-prefix", "", "Redis key prefix of the app (default: gosite's const Project + \":\")")
		fs.BoolVar(&o.MoveEnv, "move-env", false, "move .env out of the project and leave a link (needed when .env is in the folder)")
		fs.BoolVar(&o.Force, "force", false, "replace .devcontainer files that differ from the templates")
		fs.BoolVar(&o.NoBranch, "no-branch", false, "do not switch to feature/hdf-agent when on main or development")
		fs.IntVar(&o.AppPort, "app-port", 0, "local port of the agent's site (default: first free from 8014)")
		fs.IntVar(&o.CMSPort, "cms-port", 0, "local port of the agent's CMS")
		fs.StringVar(&o.AgentAuth, "agent-auth", "", "how the agent signs in to Claude when hdf/profile.yml does not say: session or api_key (default: asks, or the organization's)")
		fs.BoolVar(&o.Rename, "rename", false, "move a checkout set up under another name to the new one (copies the agent's keys)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		o.Dir, o.Name = *dir, *name
		st, err := stack(true)
		if err != nil {
			return err
		}
		return st.Init(ctx, o)
	case "check":
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if err := checkProject(*dir, out); err != nil {
			return err
		}
		fmt.Fprintln(out, "the agent environment is ready: hdf agent up")
		return nil
	case "keys":
		var o pack.KeysOptions
		fs.BoolVar(&o.All, "all", false, "ask for every key, not only the empty ones (Enter keeps a value)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		o.Dir, o.Name = *dir, *name
		st, err := stack(false)
		if err != nil {
			return err
		}
		return st.Keys(o)
	case "seed":
		var o pack.SeedOptions
		fs.StringVar(&o.FromContainer, "from-container", "", "Mongo container to copy from (no auth, e.g. gosite-mongo)")
		fs.StringVar(&o.FromDB, "db", "", "database to copy (default: the project's)")
		fs.StringVar(&o.File, "file", "", "file in hdf seed format (one JSON line per document)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		o.Dir, o.Name = *dir, *name
		st, err := stack(false)
		if err != nil {
			return err
		}
		return st.Seed(ctx, o)
	case "remove":
		var o pack.RemoveOptions
		fs.BoolVar(&o.DropData, "drop-data", false, "also delete the project's agent database and Redis keys")
		fs.BoolVar(&o.RestoreEnv, "restore-env", false, "move .env back into the project")
		fs.BoolVar(&o.DropWork, "drop-work", false, "remove the agent's own clone even when it holds work that is not pushed")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		o.Dir, o.Name = *dir, *name
		st, err := stack(false)
		if err != nil {
			return err
		}
		return st.Remove(ctx, o)
	}
	return fmt.Errorf("unknown project command %q", args[0])
}

func runAgent(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: hdf agent up|down|status|shell|login [--dir .] [--role generator] [--task TICKET]")
	}
	fs := flag.NewFlagSet("hdf agent "+args[0], flag.ContinueOnError)
	fs.SetOutput(out)
	dir := fs.String("dir", ".", "project folder")
	role := fs.String("role", "generator", "agent function in the container: generator, evaluator or planner")
	task := fs.String("task", "", "tracker ticket to choose in the container after up (hdf task use), so the task guard lets the agent work")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	compose, err := filepath.Abs(filepath.Join(*dir, ".devcontainer", "compose.yml"))
	if err != nil {
		return err
	}
	for _, f := range []string{compose, filepath.Join(filepath.Dir(compose), ".env")} {
		if _, err := os.Stat(f); err != nil {
			return fmt.Errorf("%s is missing: run hdf project init", f)
		}
	}
	switch *role {
	case "generator", "evaluator", "planner":
	default:
		return fmt.Errorf("unknown role %q", *role)
	}
	dc := func(a ...string) error {
		e, err := engine.FromEnv()
		if err != nil {
			return err
		}
		cmd := exec.CommandContext(ctx, e.Bin, e.ComposeArgs(append([]string{"-f", compose}, a...)...)...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, out, errOut
		cmd.Env = append(os.Environ(), "HDF_AGENT_ROLE="+*role)
		return cmd.Run()
	}
	switch args[0] {
	case "up":
		if err := checkProject(*dir, out); err != nil {
			return err
		}
		in, err := newInfra(out)
		if err != nil {
			return err
		}
		if err := in.Up(ctx); err != nil {
			return err
		}
		if err := dc("build"); err != nil {
			return err
		}
		// Go modules are fetched here, by the person starting the agent, in a
		// one-off container without the firewall: proxy.golang.org redirects
		// downloads to storage.googleapis.com, which the agent may not reach.
		// They land in the agent's module volume; the agent itself stays closed.
		if _, err := os.Stat(filepath.Join(*dir, "go.mod")); err == nil {
			fmt.Fprintln(out, "fetching Go modules for the agent (outside its firewall)")
			if err := dc("run", "--rm", "--no-deps", "-T", "--user", "agente", "--entrypoint", "go", "agent", "mod", "download"); err != nil {
				return err
			}
		}
		if err := dc("up", "-d"); err != nil {
			return err
		}
		if err := waitFirewall(ctx, compose); err != nil {
			return err
		}
		if *task != "" {
			if err := dc("exec", "-T", "-u", "agente", "-w", "/workspace", "agent", "hdf", "task", "use", *task); err != nil {
				return fmt.Errorf("container is up, but choosing %s failed: %w", *task, err)
			}
		}
		fmt.Fprintln(out, "agent container is up. Open a shell: hdf agent shell; then run hdf-claude.")
		return nil
	case "down":
		return dc("down")
	case "status":
		return dc("ps")
	case "shell":
		return dc("exec", "-u", "agente", "agent", "bash")
	case "login":
		// A one-off container behind the same firewall, on the agent's Claude
		// volume: the login stays there for every later run. It needs no
		// other check: signing in is one of the things the check asks for.
		in, err := newInfra(out)
		if err != nil {
			return err
		}
		if err := in.Up(ctx); err != nil {
			return err
		}
		if err := dc("build"); err != nil {
			return err
		}
		fmt.Fprintln(out, "sign in with the Claude account that works on this project; the login stays in the agent's volume")
		if err := dc("run", "--rm", "--no-deps", "agent", "claude", "auth", "login"); err != nil {
			return err
		}
		return checkProject(*dir, out)
	}
	return fmt.Errorf("unknown agent command %q", args[0])
}

func runTask(ctx context.Context, args []string, out, errOut io.Writer) (int, error) {
	if len(args) == 0 {
		return 2, errors.New("usage: hdf task list|show|use|current|clear|move|verdict|check|guard")
	}
	fs := flag.NewFlagSet("hdf task "+args[0], flag.ContinueOnError)
	fs.SetOutput(out)
	dir := fs.String("dir", ".", "project folder (with hdf/profile.yml)")
	var r notes.Request
	note := ""
	result := ""
	if args[0] == "move" {
		fs.StringVar(&r.Fn, "fn", agentRole(), "agent function writing the note: planner, generator, evaluator or specialist (default: the agent container's role)")
		fs.IntVar(&r.HP, "hp", 0, "HP from DRIVE (when moving to ready, or with --reason scope_change)")
		fs.StringVar(&r.Drive, "drive", "", "DRIVE ratings, e.g. D3,R2,I2,V4,E3")
		fs.StringVar(&r.Reason, "reason", "", "short code: missing_access, criteria_failed, scope_change, ...")
		fs.StringVar(&r.Evidence, "evidence", "", "PR, CI run or commit URL")
		fs.StringVar(&r.Previous, "prev", "", "ticket of the task a client rejection replaced (first note only)")
		fs.StringVar(&note, "note", "", "text for people, after the marker line")
	}
	if args[0] == "verdict" {
		fs.StringVar(&result, "result", "", "evaluation result: pass or fail")
		fs.StringVar(&r.Evidence, "evidence", "", "PR or CI run URL checked")
		fs.StringVar(&note, "note", "", "short summary for people (each criterion and its check)")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return 2, err
	}
	pos := fs.Args()
	prof, err := config.LoadProfile(*dir)
	if err != nil {
		return 1, err
	}
	tr, err := newTracker(prof)
	if err != nil {
		return 1, err
	}
	s := &task.Service{
		Tracker:  tr,
		Profile:  prof,
		Out:      out,
		StateDir: filepath.Join(config.Dir(), "state"),
	}
	need := func(n int, what string) error {
		if len(pos) != n {
			return fmt.Errorf("usage: hdf task %s %s", args[0], what)
		}
		return nil
	}
	switch args[0] {
	case "list":
		return code(s.List(ctx))
	case "show", "use", "check":
		if err := need(1, "TICKET"); err != nil {
			return 2, err
		}
		switch args[0] {
		case "show":
			return code(s.Show(ctx, pos[0]))
		case "use":
			return code(s.Use(ctx, pos[0]))
		}
		n, err := s.Check(ctx, pos[0])
		if err != nil {
			return 1, err
		}
		if n > 0 {
			return 1, nil
		}
		fmt.Fprintln(out, "all notes are valid")
		return 0, nil
	case "current":
		t, err := s.Current()
		if err != nil {
			return 1, err
		}
		fmt.Fprintln(out, t)
		return 0, nil
	case "clear":
		return code(s.Clear())
	case "guard":
		if !prof.RequireTask {
			return 0, nil
		}
		if _, err := s.Current(); err != nil {
			fmt.Fprintln(errOut, "HDF: no task chosen. Ask the person which tracker task this work is for, then run `hdf task use <ticket>`.")
			return 2, nil
		}
		return 0, nil
	case "move":
		ticket := ""
		switch len(pos) {
		case 1:
			if ticket, err = s.Current(); err != nil {
				return 1, err
			}
			r.To = pos[0]
		case 2:
			ticket, r.To = pos[0], pos[1]
		default:
			return 2, errors.New("usage: hdf task move [TICKET] STATE --fn FUNCTION")
		}
		if r.Fn == "" {
			return 2, errors.New("give --fn (planner, generator, evaluator or specialist) or set HDF_AGENT_ROLE")
		}
		if err := checkFn(agentRole(), r.Fn); err != nil {
			return 2, err
		}
		r.Reason = strings.TrimSpace(r.Reason)
		return code(s.Move(ctx, ticket, r, note))
	case "verdict":
		ticket := ""
		switch len(pos) {
		case 0:
			if ticket, err = s.Current(); err != nil {
				return 1, err
			}
		case 1:
			ticket = pos[0]
		default:
			return 2, errors.New("usage: hdf task verdict --result pass|fail --evidence URL [--note TEXT] [TICKET]")
		}
		// Only the evaluator agent records a verdict: the role comes from the
		// container, not from a flag.
		if role := agentRole(); role != "evaluator" {
			return 2, fmt.Errorf("only the evaluator agent records a verdict (this environment runs %s)", orNone(role))
		}
		return code(s.Verdict(ctx, ticket, strings.TrimSpace(result), r.Evidence, note))
	}
	return 2, fmt.Errorf("unknown task command %q", args[0])
}

func runWatch(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("hdf watch", flag.ContinueOnError)
	fs.SetOutput(out)
	dir := fs.String("dir", ".", "project folder (with hdf/profile.yml)")
	demo := fs.Bool("demo", false, "show a made-up project that moves on its own (no tracker, no agent)")
	noAnim := fs.Bool("no-anim", false, "no motion: redraw once a second")
	every := fs.Duration("every", 30*time.Second, "how often the tracker is read")
	wall := fs.Bool("wall", false, "office screen: one project per tmux pane, read from a distance, alerts on top")
	title := fs.String("title", "", "name shown for the project (default: the folder name)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("usage: hdf watch [--dir .] [--demo] [--wall] [--title name] [--no-anim] [--every 30s]")
	}
	if *every < 10*time.Second {
		return errors.New("--every must be 10s or more: each read calls the tracker several times")
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	o := watch.Options{
		Project: filepath.Base(abs),
		Every:   *every,
		Anim:    !*noAnim && os.Getenv("HDF_NO_ANIM") == "",
		Color:   os.Getenv("NO_COLOR") == "",
		Wall:    *wall,
	}
	if *title != "" {
		o.Project = *title
	}
	if *demo {
		// Each title gets its own demo: a different moment, with or
		// without the blocked task, so a demo wall shows different panes.
		h := fnv.New32a()
		h.Write([]byte(*title))
		v := h.Sum32()
		d := watch.Demo{Start: time.Now().Add(-time.Duration(v%7) * 12 * time.Second), Calm: v%2 == 1, Done: 1 + int(v%4)}
		o.Tasks, o.Activity, o.TZ, o.WIPLimit, o.Every = d, d, time.Local, 10, 10*time.Second
		if *title == "" {
			o.Project = "demo"
		}
		return watch.Run(ctx, o)
	}
	prof, err := config.LoadProfile(abs)
	if err != nil {
		return err
	}
	tr, err := newTracker(prof)
	if err != nil {
		return err
	}
	s := &task.Service{Tracker: tr, Profile: prof, Out: io.Discard}
	o.Tasks, o.Activity = watch.Tracker{S: s}, watch.Files{Dir: abs}
	o.TZ, o.WIPLimit, o.BlockedInWIP = prof.Timezone, prof.WIPLimitHP, prof.BlockedInWIP
	return watch.Run(ctx, o)
}

// roleFile is written by the agent container's entrypoint, as root, before it
// hands over to the agent's user: the agent cannot change it, while it can
// change its own environment (and so write as another function, such as a
// generator writing the evaluator's notes).
var roleFile = "/etc/hdf/role"

// agentRole is the agent function of this container: the role file, else
// HDF_AGENT_ROLE; "" outside the container.
func agentRole() string {
	if b, err := os.ReadFile(roleFile); err == nil {
		if r := strings.TrimSpace(string(b)); r != "" {
			return r
		}
	}
	return os.Getenv("HDF_AGENT_ROLE")
}

// checkFn says whether this environment may write a note as fn. The agent
// container writes only as its own role. Outside it (no role, or the
// specialist's host session) only the specialist writes: the agent functions
// run in the container (isolation.environment, rule 19).
func checkFn(role, fn string) error {
	switch {
	case role != "" && role != "specialist" && fn != role:
		return fmt.Errorf("this environment runs the %s agent: --fn must be %s", role, role)
	case (role == "" || role == "specialist") && fn != "specialist":
		return fmt.Errorf("--fn %s: the %s works in the agent container (hdf agent up --role %s); here only the specialist records transitions (--fn specialist)", fn, fn, fn)
	}
	return nil
}

// waitFirewall waits until the agent's entrypoint has set the firewall and
// handed over to the unprivileged user (PID 1 no longer runs as root).
func waitFirewall(ctx context.Context, compose string) error {
	e, err := engine.FromEnv()
	if err != nil {
		return err
	}
	for i := 0; i < 60; i++ {
		out, err := exec.CommandContext(ctx, e.Bin, e.ComposeArgs("-f", compose, "exec", "-T", "agent",
			"awk", "/^Uid:/{print $2}", "/proc/1/status")...).Output()
		if err == nil {
			if uid := strings.TrimSpace(string(out)); uid != "" && uid != "0" {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return errors.New("the agent container did not finish setting its firewall in 60s: see docker compose logs agent")
}

func code(err error) (int, error) {
	if err != nil {
		return 1, err
	}
	return 0, nil
}

func orNone(s string) string {
	if s == "" {
		return "no agent"
	}
	return "the " + s + " agent"
}

// newTracker finds the adapter the profile names (workflow.tracker). Tests
// replace it.
var newTracker = func(prof config.Profile) (tracker.Tracker, error) {
	path, err := tracker.Lookup(config.AdaptersDir(), prof.Tracker)
	if err != nil {
		return nil, err
	}
	return &tracker.Exec{Path: path, Config: prof.TrackerConfig}, nil
}

func runDoctor(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	dir := fs.String("dir", ".", "project folder")
	if err := fs.Parse(args); err != nil {
		return err
	}
	g, err := newGosite(out)
	if err != nil {
		return err
	}
	return g.Doctor(ctx, *dir)
}

// orgs returns the organization packs of this machine. The hdf CLI's source
// folder, which adapters build against, is the one make install recorded.
func orgs(out io.Writer) *org.Orgs {
	src, _ := os.ReadFile(filepath.Join(config.Dir(), "source"))
	return &org.Orgs{Dir: config.Dir(), Source: strings.TrimSpace(string(src)), Out: out}
}

func runOrg(ctx context.Context, args []string, out io.Writer) error {
	const use = "usage: hdf org add URL | update [NAME] | list | remove NAME | sync | dist [--dir .] [--source CLI] OUT"
	if len(args) == 0 {
		return errors.New(use)
	}
	o := orgs(out)
	one := func() (string, error) {
		if len(args) != 2 {
			return "", errors.New(use)
		}
		return args[1], nil
	}
	switch args[0] {
	case "add":
		src, err := one()
		if err != nil {
			return err
		}
		return o.Add(ctx, src)
	case "update":
		if len(args) == 1 {
			names, err := o.Names()
			if err != nil {
				return err
			}
			for _, n := range names {
				if err := o.Update(ctx, n); err != nil {
					return fmt.Errorf("%s: %w", n, err)
				}
			}
			return nil
		}
		name, err := one()
		if err != nil {
			return err
		}
		return o.Update(ctx, name)
	case "list":
		return o.List()
	case "remove":
		name, err := one()
		if err != nil {
			return err
		}
		return o.Remove(name)
	case "sync":
		return o.Sync(ctx)
	case "dist":
		fs := flag.NewFlagSet("hdf org dist", flag.ContinueOnError)
		fs.SetOutput(out)
		dir := fs.String("dir", ".", "the pack's folder (a git clone)")
		source := fs.String("source", o.Source, "the hdf CLI's source (its cli folder)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New(use)
		}
		if *source != "" {
			abs, err := filepath.Abs(*source)
			if err != nil {
				return err
			}
			o.Source = abs
		}
		return o.Dist(ctx, *dir, fs.Arg(0))
	}
	return errors.New(use)
}
