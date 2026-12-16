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
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // America/Bogota on machines without a zoneinfo database

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
	"github.com/Avanxo-Technology/hdf/cli/internal/engine"
	"github.com/Avanxo-Technology/hdf/cli/internal/notes"
	"github.com/Avanxo-Technology/hdf/cli/internal/org"
	"github.com/Avanxo-Technology/hdf/cli/internal/pack"
	"github.com/Avanxo-Technology/hdf/cli/internal/role"
	"github.com/Avanxo-Technology/hdf/cli/internal/sys"
	"github.com/Avanxo-Technology/hdf/cli/internal/task"
	"github.com/Avanxo-Technology/hdf/cli/internal/watch"
	"github.com/Avanxo-Technology/hdf/cli/tracker"
	"github.com/charmbracelet/x/term"
)

var version = "dev"

const usage = `hdf: agent environments and task telemetry for HDF projects

  hdf doctor [--dir .]               check this machine for HDF, and the project in --dir
  hdf engine [use NAME]              show or choose this machine's container engine
  hdf org add URL                    add your organization's pack (its profile, plugins and tracker adapters)
  hdf org update [NAME] | list | remove NAME
  hdf org dist [--dir .] [--source CLI] OUT  build a pack's adapters for its hdf-dist branch (the pack's CI)

  hdf project init   [flags]         set up the project's agent environment from its hdf/agent/ files
  hdf project check  [--dir .]       report what keeps the agent from starting (init and agent up run it)
  hdf project keys   [--dir .] [--all]  add or change the agent's keys (asks at the terminal)
  hdf project seed   [--dir .] [ARGS]  run the project's hdf/agent/seed (its test data)
  hdf project remove [flags]         take the project's agent environment off this machine

  hdf firewall list [--dir .]        the hosts the project's agent may reach, and where each comes from
  hdf firewall add URL [--dir .]     let the agent reach URL's host (hdf/profile.yml, within the organization's profile)
  hdf firewall remove HOST [--dir .]

  hdf agent up|down|status|shell     run the project's agent container (.devcontainer/compose.yml)
  hdf agent run --task TICKET [--role generator|evaluator] [--handoff] [--skip-qa-check]
                                     start the agent on a task without a terminal; prints its log
  hdf agent base                     build hdf's base image of the agent (up and the dev container run it)
  hdf agent login                    sign the agent's Claude Code in to a Claude subscription (agent_auth: session)

  hdf role use maintainer --reason TEXT [--for 2h]
                                     host only, in your own terminal: switch Claude sessions in
                                     this checkout to the maintainer role (HDF infrastructure only,
                                     exception to rule 19) until it expires; needs isolation.maintainer
  hdf role show | clear              the active role and time left; back to the host role
  hdf task list                      open tasks of the project, with their HDF state
  hdf task show  TICKET              state, HP and time in each state (America/Bogota)
  hdf task notes TICKET              every HDF note of the task: DRIVE, reasons, evidence, findings
  hdf task use   TICKET              choose the task to work on
  hdf task current | clear           show or forget the chosen task
  hdf task move  [TICKET] STATE      record a transition (internal note) and move the tracker
                                     --internal with ready: a task with no client (no verdict)
                                     --needs-qa with ready: the evaluator checks QA after the deploy
                                     executing -> ready --reason reassigned: the specialist reassigns it
                                     delivery -> closure --internal --reason R --note T: no client after all
                                     delivery --reason no_release: nothing to deploy (workflow.delivery_needs_deployment)
  hdf task remark [TICKET] --note T  a note that keeps the state (a correction, also after closure)
  hdf task release --event E [TICKET] specialist only: record approval, integration, deployment, rollback
                                     or correction (--content, --evidence, ...); keeps the state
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
	case "engine":
		return code(runEngine(ctx, args[1:], out))
	case "firewall":
		return code(runFirewall(args[1:], out))
	case "org":
		return code(runOrg(ctx, args[1:], out))
	case "project":
		return code(runProject(ctx, args[1:], out))
	case "agent":
		return code(runAgent(ctx, args[1:], out, errOut))
	case "task":
		return runTask(ctx, args[1:], out, errOut)
	case "watch":
		return code(runWatch(ctx, args[1:], out))
	case "role":
		return code(runRole(ctx, args[1:], out))
	}
	fmt.Fprint(errOut, usage)
	return 2, fmt.Errorf("unknown command %q", args[0])
}

// newProject returns the project commands with this machine's engine. A
// machine without one still runs the commands that need none.
func newProject(out io.Writer) (*pack.Project, error) {
	g := &pack.Project{R: sys.Exec{}, Out: out}
	g.Engine, g.EngineFrom, g.EngineErr = machine(out).Resolve()
	if term.IsTerminal(os.Stdin.Fd()) {
		g.Ask = ask(out)
	}
	return g, nil
}

// machine picks this machine's container engine; at a terminal it asks
// when several are installed.
func machine(out io.Writer) engine.Machine {
	var m engine.Machine
	if !term.IsTerminal(os.Stdin.Fd()) {
		return m
	}
	a := ask(out)
	m.Ask = func(names []string) (string, error) {
		fmt.Fprintln(out, "This machine has several container engines. hdf keeps the one you choose; hdf engine use changes it.")
		for range 3 {
			ans, err := a("Container engine ("+strings.Join(names, ", ")+"): ", false)
			if err != nil {
				return "", err
			}
			if slices.Contains(names, strings.TrimSpace(ans)) {
				return strings.TrimSpace(ans), nil
			}
		}
		return "", errors.New("no container engine chosen: run hdf engine use NAME")
	}
	return m
}

func runEngine(ctx context.Context, args []string, out io.Writer) error {
	const use = "usage: hdf engine [use NAME]"
	m := machine(out)
	switch {
	case len(args) == 0:
		e, from, err := m.Resolve()
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%s (%s), %s\n", e.Name, e.Label, describeSource(from))
		run := func(a ...string) (string, error) { return sys.Exec{}.Run(ctx, nil, e.Bin, a...) }
		if _, err := run("info", "-f", e.VersionFormat); err != nil {
			fmt.Fprintf(out, "  not running: %s\n", e.Start)
		} else if p := e.Product(run); p != "" {
			fmt.Fprintf(out, "  runs on: %s\n", p)
		}
		var in []string
		for _, i := range m.Installed() {
			in = append(in, i.Name)
		}
		fmt.Fprintf(out, "  hdf supports: %s; in PATH: %s\n", strings.Join(engine.Names(), ", "), strings.Join(in, ", "))
		return nil
	case len(args) == 2 && args[0] == "use":
		before := m.Recorded()
		e, err := m.Use(args[1])
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "This machine uses %s (%s).\n", e.Name, e.Label)
		if before != "" && before != e.Name {
			fmt.Fprintf(out, "The agents' images and volumes (their databases and Claude logins) stay in %s. The next hdf agent up builds the images in %s, with empty volumes: seed again, and run hdf agent login if the agent used it.\n", before, e.Name)
		}
		if env := os.Getenv("HDF_ENGINE"); env != "" && env != e.Name {
			fmt.Fprintf(out, "HDF_ENGINE=%s in this shell still overrides it.\n", env)
		}
		return nil
	}
	return errors.New(use)
}

func runFirewall(args []string, out io.Writer) error {
	const use = "usage: hdf firewall list | add URL | remove HOST [--dir .]"
	if len(args) == 0 {
		return errors.New(use)
	}
	fs := flag.NewFlagSet("firewall "+args[0], flag.ContinueOnError)
	dir := fs.String("dir", ".", "project folder")
	// Flags may come before or after the URL.
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) > 1 {
		if err := fs.Parse(rest[1:]); err != nil {
			return err
		}
		rest = append(rest[:1], fs.Args()...)
	}
	g := &pack.Project{R: sys.Exec{}, Out: out}
	switch {
	case args[0] == "list" && len(rest) == 0:
		return g.FirewallList(*dir)
	case (args[0] == "add" || args[0] == "remove") && len(rest) == 1:
		if err := pack.RefuseAgentSession(); err != nil {
			return err
		}
		if args[0] == "add" {
			return g.FirewallAdd(*dir, rest[0])
		}
		return g.FirewallRemove(*dir, rest[0])
	}
	return errors.New(use)
}

func describeSource(s engine.Source) string {
	switch s {
	case engine.FromEnv:
		return "from HDF_ENGINE in this shell"
	case engine.FromDetected:
		return "the only engine in PATH, now kept (hdf engine use changes it)"
	case engine.FromChosen:
		return "your choice, now kept (hdf engine use changes it)"
	}
	return "kept for this machine (hdf engine use changes it)"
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

func runProject(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: hdf project init|check|keys|seed|remove [flags]")
	}
	g, err := newProject(out)
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("hdf project "+args[0], flag.ContinueOnError)
	fs.SetOutput(out)
	dir := fs.String("dir", ".", "project folder")
	name := fs.String("name", "", "project name (default: the checkout's, else meta.name of hdf/profile.yml, else the folder name)")
	switch args[0] {
	case "init":
		var o pack.InitOptions
		fs.BoolVar(&o.MoveEnv, "move-env", false, "move .env out of the project and leave a link (needed when .env is in the folder)")
		fs.BoolVar(&o.NoBranch, "no-branch", false, "do not switch to feature/hdf-agent when on main or development")
		fs.IntVar(&o.AppPort, "app-port", 0, "local port of the agent's app (default: first free from 8014)")
		fs.StringVar(&o.AgentAuth, "agent-auth", "", "how the agent signs in to Claude when hdf/profile.yml does not say: session or api_key (default: asks, or the organization's)")
		fs.BoolVar(&o.Rename, "rename", false, "move a checkout set up under another name to the new one (copies the agent's keys)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		o.Dir, o.Name = *dir, *name
		return g.Init(ctx, o)
	case "check":
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if err := pack.Check(*dir); err != nil {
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
		return g.Keys(o)
	case "seed":
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return g.Seed(ctx, pack.SeedOptions{Dir: *dir, Name: *name, Args: fs.Args()})
	case "remove":
		var o pack.RemoveOptions
		fs.BoolVar(&o.DropData, "drop-data", false, "also delete the stack's volumes: the services' data and the agent's Claude login")
		fs.BoolVar(&o.RestoreEnv, "restore-env", false, "move .env back into the project")
		fs.BoolVar(&o.DropWork, "drop-work", false, "remove the agent's own clone even when it holds work that is not pushed")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		o.Dir, o.Name = *dir, *name
		return g.Remove(ctx, o)
	}
	return fmt.Errorf("unknown project command %q", args[0])
}

func runAgent(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: hdf agent up|run|down|status|shell|login|base [--dir .] [--role generator] [--task TICKET]")
	}
	fs := flag.NewFlagSet("hdf agent "+args[0], flag.ContinueOnError)
	fs.SetOutput(out)
	dir := fs.String("dir", ".", "project folder")
	role := fs.String("role", "generator", "agent function in the container: generator, evaluator or planner")
	ticket := fs.String("task", "", "tracker ticket to choose in the container after up (hdf task use), so the task guard lets the agent work")
	handoff := false
	if args[0] == "run" {
		fs.BoolVar(&handoff, "handoff", false, "wait for the Generator to end, then start the Evaluator when the task lets it (also on with workflow.handoff.generator_to_evaluator: automatic)")
	}
	skipQA := false
	if args[0] == "run" {
		fs.BoolVar(&skipQA, "skip-qa-check", false, "start the Evaluator although it cannot open QA from its container; it then blocks the task with qa_no_access")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q: give flags only", fs.Arg(0))
	}
	st, err := newComposeStack(*dir, out, errOut)
	if err != nil {
		return err
	}
	switch *role {
	case "generator", "evaluator", "planner":
	default:
		return fmt.Errorf("unknown role %q", *role)
	}
	switch args[0] {
	case "base":
		return st.base(ctx, *role)
	case "up":
		if err := st.Up(ctx, *role); err != nil {
			return err
		}
		if *ticket != "" {
			if err := st.run(ctx, *role, "exec", "-T", "-u", "agente", "-w", "/workspace", "agent", "hdf", "task", "use", *ticket); err != nil {
				return fmt.Errorf("container is up, but choosing %s failed: %w", *ticket, err)
			}
		}
		fmt.Fprintln(out, "agent container is up. Open a shell: hdf agent shell; then run hdf-claude.")
		return nil
	case "run":
		r, err := newAgentRun(*dir, *ticket, *role, handoff, out, st)
		if err != nil {
			return err
		}
		r.SkipQACheck = skipQA
		return r.Run(ctx)
	case "down":
		return st.run(ctx, *role, "down")
	case "status":
		return st.run(ctx, *role, "ps")
	case "shell":
		return st.run(ctx, *role, "exec", "-u", "agente", "agent", "bash")
	case "login":
		// A one-off container behind the same firewall, on the agent's Claude
		// volume: the login stays there for every later run. It needs no
		// other check: signing in is one of the things the check asks for.
		if err := st.base(ctx, *role); err != nil {
			return err
		}
		if err := st.run(ctx, *role, "build"); err != nil {
			return err
		}
		fmt.Fprintln(out, "sign in with the Claude account that works on this project; the login stays in the agent's volume")
		if err := st.run(ctx, *role, "run", "--rm", "--no-deps", "agent", "claude", "auth", "login"); err != nil {
			return err
		}
		return pack.Check(*dir)
	}
	return fmt.Errorf("unknown agent command %q", args[0])
}

// composeStack runs the engine's compose on a project's agent stack
// (.devcontainer/compose.yml), with HDF_AGENT_ROLE set to the agent's role.
type composeStack struct {
	dir, compose, envFile string
	e                     engine.Engine
	out, errOut           io.Writer
}

func newComposeStack(dir string, out, errOut io.Writer) (*composeStack, error) {
	compose, err := filepath.Abs(filepath.Join(dir, ".devcontainer", "compose.yml"))
	if err != nil {
		return nil, err
	}
	envFile := filepath.Join(filepath.Dir(compose), ".env")
	for _, f := range []string{compose, envFile} {
		if _, err := os.Stat(f); err != nil {
			return nil, fmt.Errorf("%s is missing: run hdf project init", f)
		}
	}
	e, _, err := machine(out).Resolve()
	if err != nil {
		return nil, err
	}
	return &composeStack{dir: dir, compose: compose, envFile: envFile, e: e, out: out, errOut: errOut}, nil
}

func (s *composeStack) cmd(ctx context.Context, role, name string, a ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, a...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, s.out, s.errOut
	cmd.Env = append(os.Environ(), "HDF_AGENT_ROLE="+role)
	return cmd
}

func (s *composeStack) composeArgs(a ...string) []string {
	return s.e.ComposeArgs(append([]string{"-f", s.compose}, a...)...)
}

// run runs a compose command; its output goes to the person.
func (s *composeStack) run(ctx context.Context, role string, a ...string) error {
	return s.cmd(ctx, role, s.e.Bin, s.composeArgs(a...)...).Run()
}

// Compose runs a compose command without input and returns its standard
// output; its errors go to the person.
func (s *composeStack) Compose(ctx context.Context, role string, a ...string) (string, error) {
	var b strings.Builder
	cmd := s.cmd(ctx, role, s.e.Bin, s.composeArgs(a...)...)
	cmd.Stdin, cmd.Stdout = nil, &b
	err := cmd.Run()
	return b.String(), err
}

// base builds hdf's base image, which the project's hdf/agent/Dockerfile
// starts FROM. Its tag follows its files, so a new hdf builds a new one.
func (s *composeStack) base(ctx context.Context, role string) error {
	local, err := config.ReadEnv(s.envFile)
	if err != nil {
		return err
	}
	tag := local.Values["HDF_AGENT_BASE"]
	if tag == "" {
		return errors.New(".devcontainer/.env has no HDF_AGENT_BASE: run hdf project init")
	}
	return s.cmd(ctx, role, s.e.Bin, "build", "-q", "-t", tag, filepath.Join(filepath.Dir(s.compose), "base")).Run()
}

// Up is hdf agent up: it checks the project, builds the images, prepares the
// agent's volumes, starts the stack with the agent in role, and waits for the
// firewall.
func (s *composeStack) Up(ctx context.Context, role string) error {
	if err := pack.Check(s.dir); err != nil {
		return err
	}
	spec, err := pack.ReadAgentSpec(s.dir)
	if err != nil {
		return err
	}
	if err := s.base(ctx, role); err != nil {
		return err
	}
	if err := s.run(ctx, role, "build"); err != nil {
		return err
	}
	// The project's volumes for the agent (x-hdf-agent.volumes) belong to
	// agente: a new volume on a folder the image lacks would be root's.
	if len(spec.Volumes) > 0 {
		a := []string{"run", "--rm", "--no-deps", "-T", "--user", "root", "--cap-add", "CHOWN", "--cap-add", "FOWNER", "--entrypoint", "install", "agent", "-d", "-o", "agente", "-g", "agente"}
		for _, v := range spec.Volumes {
			_, path, _ := strings.Cut(v, ":")
			a = append(a, path)
		}
		if err := s.run(ctx, role, a...); err != nil {
			return err
		}
	}
	// x-hdf-agent.prepare runs here, started by the person, in a one-off
	// agent container without the firewall (e.g. fetching Go modules,
	// whose proxy redirects to hosts the agent may not reach). It writes
	// into the agent's volumes; the agent itself stays closed.
	if len(spec.Prepare) > 0 {
		fmt.Fprintf(s.out, "preparing the agent (outside its firewall): %s\n", strings.Join(spec.Prepare, " "))
		a := append([]string{"run", "--rm", "--no-deps", "-T", "--user", "agente", "--entrypoint", spec.Prepare[0], "agent"}, spec.Prepare[1:]...)
		if err := s.run(ctx, role, a...); err != nil {
			return err
		}
	}
	if err := s.run(ctx, role, "up", "-d"); err != nil {
		return err
	}
	return waitFirewall(ctx, s.e, s.compose)
}

const taskUsage = "usage: hdf task list|show|notes|use|current|clear|move|remark|release|verdict|check|guard (hdf help lists what each does)"

func runTask(ctx context.Context, args []string, out, errOut io.Writer) (int, error) {
	if len(args) == 0 {
		return 2, errors.New(taskUsage)
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprintln(out, taskUsage)
		return 0, nil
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
		fs.BoolVar(&r.Internal, "internal", false, "with ready, by the specialist: an internal task with no client verdict (delivery goes to closure); also on delivery -> closure, with --reason and --note, when the plan missed it")
		fs.BoolVar(&r.NeedsQA, "needs-qa", false, "with ready, by the specialist: the criteria are checked in QA; the handoff starts the evaluator after the merge into the QA branch and the deploy")
	}
	var rel notes.Event
	if args[0] == "release" {
		fs.StringVar(&rel.Type, "event", "", "approval, approval_invalidated, integration, deployment, rollback or correction")
		fs.StringVar(&rel.Content, "content", "", "the exact version: commit, tag or content id")
		fs.StringVar(&rel.Approval, "approval", "", "with approval: reference of the approval in the protected control (URL)")
		fs.StringVar(&rel.Approver, "approver", "", "with approval: specialist or substitute")
		fs.StringVar(&rel.Irreversible, "irreversible", "", "with approval: true or false")
		fs.StringVar(&rel.Evidence, "evidence", "", "URL of the merge, the deploy or the live check")
		fs.StringVar(&rel.Signal, "signal", "", "with rollback: the signal that was met")
		fs.StringVar(&rel.Target, "target", "", "with rollback: the version it went back to")
		fs.StringVar(&note, "note", "", "text for people, e.g. the data changes and checks done")
	}
	if args[0] == "remark" {
		fs.StringVar(&r.Fn, "fn", agentRole(), "agent function writing the note (default: the agent container's role)")
		fs.StringVar(&note, "note", "", "the text: a correction or an addition (required)")
	}
	if args[0] == "verdict" {
		fs.StringVar(&result, "result", "", "evaluation result: pass or fail")
		fs.StringVar(&r.Evidence, "evidence", "", "PR or CI run URL checked")
		fs.StringVar(&note, "note", "", "short summary for people (each criterion and its check)")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return 2, err
	}
	if args[0] == "release" && agentRole() != "" {
		return 2, errors.New("the agent never writes release notes: the specialist records them, as a person, outside the agent's session")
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
	case "show", "notes", "use", "check":
		if err := need(1, "TICKET"); err != nil {
			return 2, err
		}
		switch args[0] {
		case "show":
			return code(s.Show(ctx, pos[0]))
		case "notes":
			return code(s.Notes(ctx, pos[0]))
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
	case "remark":
		ticket := ""
		switch len(pos) {
		case 0:
			if ticket, err = s.Current(); err != nil {
				return 1, err
			}
		case 1:
			ticket = pos[0]
		default:
			return 2, errors.New("usage: hdf task remark --note TEXT [--fn FUNCTION] [TICKET]")
		}
		if r.Fn == "" {
			return 2, errors.New("give --fn (planner, generator, evaluator or specialist) or set HDF_AGENT_ROLE")
		}
		if err := checkFn(agentRole(), r.Fn); err != nil {
			return 2, err
		}
		return code(s.Remark(ctx, ticket, r.Fn, note))
	case "release":
		ticket := ""
		switch len(pos) {
		case 0:
			if ticket, err = s.Current(); err != nil {
				return 1, err
			}
		case 1:
			ticket = pos[0]
		default:
			return 2, errors.New("usage: hdf task release --event deployment --content COMMIT --evidence URL [--note TEXT] [TICKET]")
		}
		return code(s.Release(ctx, ticket, rel, note))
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
	return 2, fmt.Errorf("unknown task command %q\n%s", args[0], taskUsage)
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
		Role:    activeRole(abs),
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

// runRole switches the person's host session to the maintainer role and back
// (exception to rule 19, recorded per rule 38). It runs only on the host:
// the guard denies `hdf role use` to every Claude session, so a person runs
// it in their own terminal.
func runRole(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: hdf role use maintainer --reason TEXT [--for 2h] | clear | show")
	}
	sub, rest := args[0], args[1:]
	fs := flag.NewFlagSet("hdf role "+sub, flag.ContinueOnError)
	fs.SetOutput(out)
	dir := fs.String("dir", ".", "project folder (with hdf/profile.yml)")
	reason := fs.String("reason", "", "what HDF infrastructure you fix (use)")
	dur := fs.Duration("for", 0, "how long the role stays on, e.g. 2h (use; default and maximum: isolation.maintainer.max_hours)")
	by := fs.String("by", "", "who switches it on (use; default: git config user.name)")
	if sub == "use" {
		if len(rest) == 0 || rest[0] != role.Maintainer {
			return errors.New("usage: hdf role use maintainer --reason TEXT [--for 2h]")
		}
		rest = rest[1:]
	}
	if err := fs.Parse(rest); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if _, err := os.Stat(roleFile); err == nil {
		return errors.New("hdf role runs on the host, in a person's terminal, never in the agent container")
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	setup, err := config.LoadSetup(abs)
	if err != nil {
		return err
	}
	if err := config.ValidName(setup.Name); err != nil {
		return fmt.Errorf("profile: meta.name: %w", err)
	}
	path := role.Path(config.Dir(), setup.Name)
	logPath := role.LogPath(config.Dir(), setup.Name)
	now := time.Now()
	host := setup.HostRole
	if host == "" {
		host = "no role"
	}
	switch sub {
	case "show":
		f, left, why := role.Active(path, abs, now)
		if why != "" {
			fmt.Fprintf(out, "role: %s (host role); maintainer is off: %s\n", host, why)
			return nil
		}
		fmt.Fprintf(out, "role: maintainer, %s left (until %s), by %s: %s\n", left.Round(time.Minute), f.ExpiresAt, orNone(f.By), f.Reason)
		return nil
	case "use":
		who := *by
		if who == "" {
			who = gitUser(abs)
		}
		f, err := role.Use(path, abs, *reason, who, *dur, role.Policy{Allowed: setup.MaintainerAllowed, MaxHours: setup.MaintainerMaxHours}, now)
		if err != nil {
			return err
		}
		if err := role.AppendLog(logPath, role.LogLine("use", f, now)); err != nil {
			return err
		}
		fmt.Fprintf(out, "role: maintainer until %s: Claude sessions in this checkout may write HDF infrastructure, never application code\n", f.ExpiresAt)
		remark(ctx, abs, out, fmt.Sprintf("HDF maintainer exception (rule 19, recorded per rule 38): %s. By %s, from %s until %s. HDF infrastructure only; its integration needs another specialist's approval (rule 8).", f.Reason, orNone(f.By), f.StartedAt, f.ExpiresAt))
		return nil
	case "clear":
		f, _, _ := role.Active(path, abs, now)
		had, err := role.Clear(path)
		if err != nil {
			return err
		}
		if !had {
			fmt.Fprintf(out, "role: %s (host role); there was no maintainer role\n", host)
			return nil
		}
		if err := role.AppendLog(logPath, role.LogLine("clear", f, now)); err != nil {
			return err
		}
		fmt.Fprintf(out, "role: back to %s (host role)\n", host)
		remark(ctx, abs, out, "HDF maintainer exception ended at "+now.UTC().Format(time.RFC3339)+".")
		return nil
	}
	return errors.New("usage: hdf role use maintainer --reason TEXT [--for 2h] | clear | show")
}

// activeRole returns what hdf watch shows of the maintainer role: "maintainer
// 1h20m left" while it is on, "" otherwise.
func activeRole(dir string) func() string {
	setup, err := config.LoadSetup(dir)
	if err != nil || config.ValidName(setup.Name) != nil {
		return nil
	}
	path := role.Path(config.Dir(), setup.Name)
	return func() string {
		if _, left, why := role.Active(path, dir, time.Now()); why == "" {
			return "maintainer " + left.Round(time.Minute).String() + " left"
		}
		return ""
	}
}

// remark records the role change on the chosen task, when there is one. A
// tracker error does not undo the change: the log keeps it.
func remark(ctx context.Context, dir string, out io.Writer, text string) {
	prof, err := config.LoadProfile(dir)
	if err != nil {
		fmt.Fprintln(out, "note: not recorded on a task:", err)
		return
	}
	tr, err := newTracker(prof)
	if err != nil {
		fmt.Fprintln(out, "note: not recorded on a task:", err)
		return
	}
	s := &task.Service{Tracker: tr, Profile: prof, Out: out, StateDir: filepath.Join(config.Dir(), "state")}
	ticket, err := s.Current()
	if err != nil {
		fmt.Fprintln(out, "note: no task chosen (hdf task use); the exception is recorded in the role log, ~/.config/hdf/roles/")
		return
	}
	if err := s.PlainNote(ctx, ticket, text); err != nil {
		fmt.Fprintf(out, "note: not recorded on %s: %v\n", ticket, err)
		return
	}
	fmt.Fprintf(out, "recorded on %s (internal note)\n", ticket)
}

func gitUser(dir string) string {
	b, err := exec.Command("git", "-C", dir, "config", "user.name").Output()
	if err == nil && strings.TrimSpace(string(b)) != "" {
		return strings.TrimSpace(string(b))
	}
	return os.Getenv("USER")
}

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
func waitFirewall(ctx context.Context, e engine.Engine, compose string) error {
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
	g, err := newProject(out)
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
