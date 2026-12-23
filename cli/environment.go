package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Avanxo-Technology/hdf/cli/internal/agentenv"
	"github.com/Avanxo-Technology/hdf/cli/internal/config"
	"github.com/Avanxo-Technology/hdf/cli/internal/engine"
	"github.com/Avanxo-Technology/hdf/cli/internal/pack"
	"github.com/Avanxo-Technology/hdf/cli/internal/sys"
)

// composeStack runs the project's agent stack (.devcontainer/compose.yml), one
// environment at a time. Up creates an environment and holds the project's
// lock; Supervise hands both to a background process, which waits for the
// end; Finish saves the work that was not pushed, destroys the environment
// and records it.
type composeStack struct {
	dir, compose, envFile string
	name                  string // the project's name on this machine
	setup                 config.Setup
	e                     engine.Engine
	out, errOut           io.Writer
	env                   *agentenv.Env
	lock                  *agentenv.Lock
}

// openStack finds the project's environment on this machine. It reads nothing
// that changes with the branch of the developer's checkout, so an environment
// can always be shown and ended.
func openStack(name string, out, errOut io.Writer) (*composeStack, error) {
	if err := config.ValidName(name); err != nil {
		return nil, fmt.Errorf("the project's name: %w (run hdf project init)", err)
	}
	e, _, err := machine(out).Resolve()
	if err != nil {
		return nil, err
	}
	env, err := agentenv.Load(name)
	if err != nil {
		return nil, err
	}
	s := &composeStack{name: name, e: e, out: out, errOut: errOut, env: env}
	if env != nil {
		s.at(env.Dir)
	}
	return s, nil
}

func (s *composeStack) at(dir string) {
	s.dir = dir
	s.compose = filepath.Join(dir, ".devcontainer", "compose.yml")
	s.envFile = filepath.Join(dir, ".devcontainer", ".env")
}

// stackName is the name the checkout in dir is set up with.
func stackName(dir string) (string, error) {
	path := filepath.Join(dir, ".devcontainer", ".env")
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("%s is missing: run hdf project init", path)
	}
	local, err := config.ReadEnv(path)
	if err != nil {
		return "", err
	}
	return local.Values["HDF_PROJECT"], nil
}

// newComposeStack is the stack of the checkout in dir, with its profile: what
// creating an environment needs.
func newComposeStack(dir string, out, errOut io.Writer) (*composeStack, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	name, err := stackName(dir)
	if err != nil {
		return nil, err
	}
	s, err := openStack(name, out, errOut)
	if err != nil {
		return nil, err
	}
	s.at(dir)
	if _, err := os.Stat(s.compose); err != nil {
		return nil, fmt.Errorf("%s is missing: run hdf project init", s.compose)
	}
	s.setup, err = config.LoadSetup(dir)
	return s, err
}

func (s *composeStack) say(format string, a ...any) { fmt.Fprintf(s.out, format+"\n", a...) }

func (s *composeStack) image() string { return "hdf-agent-" + s.name }

// spare is how much longer than the profile's limit the container itself
// lasts: hdf ends it first, unless hdf was cut off.
const spare = 2 * time.Minute

// vars are the variables of the current environment for the compose file.
func (s *composeStack) vars() []string {
	if s.env == nil {
		return nil
	}
	l := s.env.Limits
	return []string{
		"COMPOSE_PROJECT_NAME=" + s.env.Stack,
		"HDF_ENVIRONMENT_ID=" + s.env.ID,
		"HDF_AGENT_ROLE=" + s.env.Role,
		"HDF_WORKSPACE=" + s.env.Workspace,
		"HDF_OUTPUT=" + s.env.Output(),
		"HDF_LIMIT_MEMORY=" + l.Memory,
		"HDF_LIMIT_CPUS=" + l.CPUs,
		"HDF_LIMIT_PROCESSES=" + l.Processes,
		"HDF_MAX_SECONDS=" + strconv.Itoa(int((s.limit() + spare).Seconds())),
	}
}

func (s *composeStack) limit() time.Duration {
	return time.Duration(s.env.Limits.Minutes()) * time.Minute
}

func (s *composeStack) cmd(ctx context.Context, name string, a ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, a...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, s.out, s.errOut
	cmd.Env = append(os.Environ(), s.vars()...)
	return cmd
}

func (s *composeStack) composeArgs(a ...string) []string {
	return s.e.ComposeArgs(append([]string{"-f", s.compose}, a...)...)
}

// run runs a compose command; its output goes to the person.
func (s *composeStack) run(ctx context.Context, a ...string) error {
	return s.cmd(ctx, s.e.Bin, s.composeArgs(a...)...).Run()
}

// Compose runs a compose command without input and returns its standard
// output; its errors go to the person.
func (s *composeStack) Compose(ctx context.Context, a ...string) (string, error) {
	return s.output(s.cmd(ctx, s.e.Bin, s.composeArgs(a...)...))
}

// engine runs an engine command and returns its standard output.
func (s *composeStack) engine(ctx context.Context, a ...string) (string, error) {
	return s.output(s.cmd(ctx, s.e.Bin, a...))
}

func (s *composeStack) output(cmd *exec.Cmd) (string, error) {
	var b strings.Builder
	cmd.Stdin, cmd.Stdout = nil, &b
	err := cmd.Run()
	return b.String(), err
}

// base builds hdf's base image, which the project's hdf/agent/Dockerfile
// starts FROM. Its tag follows its files, so a new hdf builds a new one.
func (s *composeStack) base(ctx context.Context) error {
	local, err := config.ReadEnv(s.envFile)
	if err != nil {
		return err
	}
	tag := local.Values["HDF_AGENT_BASE"]
	if tag == "" {
		return errors.New(".devcontainer/.env has no HDF_AGENT_BASE: run hdf project init")
	}
	return s.cmd(ctx, s.e.Bin, "build", "-q", "-t", tag, filepath.Join(filepath.Dir(s.compose), "base")).Run()
}

// Up creates a new environment with the agent in role: a new clone, new
// volumes and new containers. It returns with the project's lock held. When
// it fails, nothing of the environment is left.
func (s *composeStack) Up(ctx context.Context, role, ticket string, attempt int) error {
	if err := pack.Check(s.dir); err != nil {
		return err
	}
	spec, err := pack.ReadAgentSpec(s.dir)
	if err != nil {
		return err
	}
	if err := s.claim(ctx); err != nil {
		return err
	}
	prof, err := config.LoadProfile(s.dir)
	if err != nil {
		s.lock.Release()
		return err
	}
	env, err := agentenv.New(s.name, s.dir, role, ticket, attempt, s.setup.AgentWorkspace == config.WorkspaceOwnClone, time.Now())
	if err != nil {
		s.lock.Release()
		return err
	}
	env.TrackerProject = prof.ProjectID
	if err := s.adopt(&env); err != nil {
		return err
	}
	if err := env.RecordCreated(); err != nil {
		return s.Abort(ctx, err)
	}
	if err := s.create(ctx, spec); err != nil {
		return s.Abort(ctx, err)
	}
	s.say("environment %s: at most %d minutes, then hdf ends it", env.ID, s.setup.Limits.Minutes())
	return nil
}

// engineID identifies the engine that this machine uses now, "" when it does
// not say.
func (s *composeStack) engineID() string {
	c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := s.engine(c, "info", "--format", "{{.ID}}")
	if id := strings.TrimSpace(out); err == nil && id != "" {
		return s.e.Name + " " + id
	}
	return ""
}

// adopt makes env the project's current environment.
func (s *composeStack) adopt(env *agentenv.Env) error {
	env.Limits, env.KeepLogin = s.setup.Limits, s.setup.AgentAuth == config.AuthSession
	env.Deadline = env.CreatedAt // the agent's start sets it
	env.Engine = s.engineID()
	env.ClearStop()
	if err := env.Save(); err != nil {
		s.lock.Release()
		return err
	}
	s.env = env
	return nil
}

// Abort destroys an environment whose session did not start, and returns why.
func (s *composeStack) Abort(ctx context.Context, why error) error {
	// A person's Ctrl-C must not stop the cleaning.
	if err := s.Finish(context.WithoutCancel(ctx), agentenv.NotStarted, -1); err != nil {
		return fmt.Errorf("%w\nThe environment was not destroyed: %v\nRun hdf agent down", why, err)
	}
	return why
}

// claim takes the project's lock and clears what an hdf that was cut off
// left behind.
func (s *composeStack) claim(ctx context.Context) error {
	lock, err := agentenv.TryLock(s.name)
	if errors.Is(err, agentenv.ErrBusy) {
		return s.busy()
	}
	if err != nil {
		return err
	}
	s.lock = lock
	if s.env, err = agentenv.Load(s.name); err != nil {
		lock.Release()
		return err
	}
	if s.env == nil {
		// Versions of hdf before the environments kept one stack per project.
		old, err := s.engine(ctx, "ps", "-q", "--filter", "label=com.docker.compose.project=hdf-"+s.name)
		if err == nil && strings.TrimSpace(old) != "" {
			err = fmt.Errorf("the agent stack hdf-%s of an earlier hdf still runs: end it with hdf agent down (its volumes stay)", s.name)
		}
		if err != nil {
			lock.Release()
		}
		return err
	}
	up, err := s.running(ctx)
	if err != nil {
		lock.Release()
		return err
	}
	if up && s.env.Supervised && s.env.End == nil && time.Now().Before(s.env.Deadline) {
		busy := s.busy()
		if err := s.Supervise(); err != nil {
			return err
		}
		return busy
	}
	s.say("the environment %s was interrupted: destroying it", s.env.ID)
	if err := s.Finish(ctx, agentenv.Interrupted, -1); err != nil {
		lock.Release()
		return err
	}
	if s.lock, err = agentenv.TryLock(s.name); err != nil {
		return err
	}
	return nil
}

func (s *composeStack) busy() error {
	env, err := agentenv.Load(s.name)
	if err != nil {
		return err
	}
	if env == nil {
		return agentenv.ErrBusy
	}
	what := "started with hdf agent up; hdf agent shell opens it"
	if env.Log != "" {
		what = "log " + s.HostPath(env, env.Log)
	}
	return fmt.Errorf("an agent environment is in use: %s (%s). Wait for its end, or end it with hdf agent down", env.ID, what)
}

// label selects what belongs to the current environment.
func (s *composeStack) label() string {
	return "label=com.docker.compose.project=" + s.env.Stack
}

// agentID is the agent's running container, "" when it does not run.
func (s *composeStack) agentID(ctx context.Context) (string, error) {
	out, err := s.engine(ctx, "ps", "-q", "--filter", s.label(), "--filter", "label=com.docker.compose.service=agent",
		"--filter", "label=com.docker.compose.oneoff=False", "--filter", "status=running")
	id, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	return id, err
}

func (s *composeStack) running(ctx context.Context) (bool, error) {
	id, err := s.agentID(ctx)
	return id != "", err
}

func (s *composeStack) create(ctx context.Context, spec pack.AgentSpec) error {
	env := s.env
	if env.OwnClone {
		if err := pack.CloneWorkspace(ctx, sys.Exec{}, s.dir, env.Workspace); err != nil {
			return err
		}
	} else {
		s.say("warning: the agent works in your checkout (isolation.agent_workspace: %s), so its folder is not new and stays at the end; own_clone gives each environment its own", s.setup.AgentWorkspace)
	}
	if err := os.MkdirAll(env.Output(), 0o755); err != nil {
		return err
	}
	if err := s.base(ctx); err != nil {
		return err
	}
	if err := s.run(ctx, "build"); err != nil {
		return err
	}
	if err := s.cleanLogin(ctx); err != nil {
		return err
	}
	// The project's volumes for the agent (x-hdf-agent.volumes) belong to
	// agente: a new volume on a folder the image lacks would be root's.
	if len(spec.Volumes) > 0 {
		a := []string{"run", "--rm", "--no-deps", "-T", "--user", "root", "--cap-add", "CHOWN", "--cap-add", "FOWNER", "--entrypoint", "install", "prepare", "-d", "-o", "agente", "-g", "agente"}
		for _, v := range spec.Volumes {
			_, path, _ := strings.Cut(v, ":")
			a = append(a, path)
		}
		if err := s.run(ctx, a...); err != nil {
			return err
		}
	}
	// x-hdf-agent.prepare runs without the firewall (e.g. fetching Go
	// modules, whose proxy redirects to hosts the agent may not reach), in a
	// container that has no key and no login. It writes into the
	// environment's volumes; the agent itself stays closed.
	if len(spec.Prepare) > 0 {
		s.say("preparing the agent (outside its firewall, without its keys): %s", strings.Join(spec.Prepare, " "))
		a := append([]string{"run", "--rm", "--no-deps", "-T", "--entrypoint", spec.Prepare[0], "prepare"}, spec.Prepare[1:]...)
		if err := s.run(ctx, a...); err != nil {
			return err
		}
	}
	env.Deadline, env.Started = time.Now().UTC().Add(s.limit()), true
	if err := env.Save(); err != nil {
		return err
	}
	if err := s.run(ctx, "up", "-d"); err != nil {
		return err
	}
	return waitFirewall(ctx, s)
}

// cleanLogin leaves only the Claude login in the agent's Claude volume, or
// nothing when the agent uses a key: no memory, history or settings of one
// execution reach another.
func (s *composeStack) cleanLogin(ctx context.Context) error {
	vol := pack.LoginVolume(s.name)
	if _, err := s.engine(ctx, "volume", "create", vol); err != nil {
		return err
	}
	script := `cd /c || exit 1
[ -f .credentials.json ] && [ ! -L .credentials.json ] || rm -rf .credentials.json
find . -mindepth 1 -maxdepth 1 ! -name .credentials.json -exec rm -rf {} +`
	if !s.env.KeepLogin {
		script = `cd /c && find . -mindepth 1 -maxdepth 1 -exec rm -rf {} +`
	}
	if _, err := s.tool(ctx, "root", []string{"-v", vol + ":/c"}, script); err != nil {
		return fmt.Errorf("clean the agent's Claude volume: %w", err)
	}
	return nil
}

// toolTime is the longest a tool container may take: what the agent wrote can
// make a program in it hang.
const toolTime = 5 * time.Minute

// tool runs a shell script in a throwaway container of the agent's image,
// with no network, no key, the environment's limits and only the given
// mounts. What an agent wrote is handled there, never by a program of this
// machine.
func (s *composeStack) tool(ctx context.Context, user string, mounts []string, script string) (string, error) {
	name := s.env.Stack + "-tool"
	l := s.env.Limits
	a := []string{"run", "--rm", "--name", name, "--label", strings.TrimPrefix(s.label(), "label="), "--pull", "never", "--network", "none",
		"--memory", l.Memory, "--cpus", l.CPUs, "--pids-limit", l.Processes,
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--user", user}
	if user == "root" {
		a = append(a, "--cap-add", "DAC_OVERRIDE", "--cap-add", "FOWNER")
	}
	a = append(append(a, mounts...), "--entrypoint", "sh", s.image(), "-c", script)
	c, cancel := context.WithTimeout(ctx, toolTime)
	defer cancel()
	out, err := s.engine(c, a...)
	if err != nil {
		// Ending the command does not end its container.
		_, _ = s.engine(context.WithoutCancel(ctx), "rm", "--force", name)
	}
	if c.Err() != nil && ctx.Err() == nil {
		err = fmt.Errorf("it took more than %s", toolTime)
	}
	return out, err
}

// Supervise hands the environment to a background process of hdf, which
// inherits the lock and lasts until the environment is destroyed.
func (s *composeStack) Supervise() error {
	s.env.Supervised = true
	if err := s.env.Save(); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	log, err := os.OpenFile(agentenv.SupervisorLog(s.name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(exe, "agent", "supervise", "--project", s.name)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.ExtraFiles = []*os.File{s.lock.F} // its file 3
	// Its own session: Ctrl-C and closing the terminal do not reach it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start the environment's supervisor: %w", err)
	}
	s.lock.Release()
	return cmd.Process.Release()
}

// Started records the session's log, so the supervisor knows what to wait for.
func (s *composeStack) Started(log string) error {
	s.env.Log = log
	return s.env.Save()
}

// supervise waits for the end of the environment and destroys it. every is
// how often it looks at the container. It goes on until the environment is
// destroyed: the engine may be down for a while, and work that cannot be
// saved waits for a person (hdf agent down --drop-work).
func (s *composeStack) supervise(ctx context.Context, tick, every time.Duration) error {
	if s.env == nil {
		return errors.New("no agent environment to supervise")
	}
	s.say("%s supervising %s until %s", time.Now().UTC().Format(time.RFC3339), s.env.ID, s.env.Deadline.Format(time.RFC3339))
	reason, exit := s.awaitEnd(ctx, tick, every)
	for wait := every; ctx.Err() == nil; wait = min(2*wait, 10*time.Minute) {
		drop := s.env.TakeStop()
		err := s.finish(ctx, reason, exit, drop)
		if err == nil {
			s.say("destroyed: %s", reason)
			return nil
		}
		s.say("%s not destroyed, trying again in %s: %v", time.Now().UTC().Format(time.RFC3339), wait, err)
		for until := time.Now().Add(wait); time.Now().Before(until); {
			if asked, _ := s.env.StopRequested(); asked || sleep(ctx, tick) != nil {
				break
			}
		}
	}
	return ctx.Err()
}

// awaitEnd returns why the environment must end, and the session's exit code.
func (s *composeStack) awaitEnd(ctx context.Context, tick, every time.Duration) (string, int) {
	misses := 0
	next := time.Now().Add(every)
	for {
		if asked, _ := s.env.StopRequested(); asked {
			return agentenv.Stopped, -1
		}
		// The deadline is a time of the clock: it also passes while the
		// machine sleeps.
		if !time.Now().Round(0).Before(s.env.Deadline) {
			return agentenv.TimeLimit, 124
		}
		if !time.Now().Before(next) {
			next = time.Now().Add(every)
			// An error is no answer about the agent: the engine may be busy,
			// or the agent at its process limit. The deadline still applies.
			id, err := s.agentID(ctx)
			switch {
			case err != nil:
			case id == "":
				misses++
			case s.env.Log == "":
				misses = 0
			default:
				out, err := s.engine(ctx, "exec", "-u", "agente", id, "sh", "-c", statusScript, "hdf-status", s.env.Log)
				if err != nil {
					break
				}
				state := strings.TrimSpace(out)
				if n, ok := strings.CutPrefix(state, "exit "); ok {
					if code, err := strconv.Atoi(n); err == nil {
						return agentenv.Completed, code
					}
				}
				if state == "running" {
					misses = 0
				} else {
					misses++
				}
			}
			if misses >= 2 {
				return agentenv.Gone, -1
			}
		}
		if sleep(ctx, tick) != nil {
			return "", -1
		}
	}
}

// saveScript keeps the work of the agent's clone that is on no remote branch
// (refs/remotes/hdf is where the clone began), then prints the branch. It
// reads the clone, mounted read-only, through a git folder of its own: only
// the objects and the refs are the clone's, so no setting or index flag that
// the agent left can hide work. Any error makes it fail: "nothing to save"
// must be an answer of git.
//   - commits.bundle: every ref that is not a remote's, detached HEADs, stashes,
//     and what was staged and then changed;
//   - changes.patch: what is not committed;
//   - nested.tar.gz: git repositories inside the clone, which a patch only
//     names.
const saveScript = `set +e -u
fail() { echo "cannot read the clone: $1" >&2; exit 1; }
cd /workspace || fail folder
src=/workspace/.git
tmp=$(mktemp -d) || fail tmp
out=/out/unpushed
rm -rf "$out" "$out.partial" && mkdir -p "$out.partial" || fail output
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_NO_REPLACE_OBJECTS=1
export GIT_AUTHOR_NAME=hdf GIT_AUTHOR_EMAIL=hdf@localhost GIT_COMMITTER_NAME=hdf GIT_COMMITTER_EMAIL=hdf@localhost
git init -q "$tmp/r" || fail init
export GIT_DIR="$tmp/r/.git" GIT_WORK_TREE=/workspace
git config core.quotePath false && git config core.fileMode true || fail config
echo "$src/objects" >"$GIT_DIR/objects/info/alternates" && echo /.hdf/ >"$GIT_DIR/info/exclude" || fail objects
rm -rf "$GIT_DIR/refs" && cp -R "$src/HEAD" "$src/refs" "$GIT_DIR/" || fail refs
for f in packed-refs shallow logs; do
  [ ! -e "$src/$f" ] || cp -R "$src/$f" "$GIT_DIR/" || fail "$f"
done
head=HEAD base=HEAD
if ! git rev-parse --verify --quiet 'HEAD^{commit}' >/dev/null; then
  # A new branch without a commit is read against an empty tree; a branch that
  # exists and cannot be read is an error.
  ref=$(git symbolic-ref HEAD) && [ ! -e "$GIT_DIR/$ref" ] || fail HEAD
  if [ -e "$GIT_DIR/packed-refs" ] && grep -qF " $ref" "$GIT_DIR/packed-refs"; then fail HEAD; fi
  head='' base=$(git hash-object -t tree -w /dev/null) || fail HEAD
fi
# Before the search: git does not ignore what is committed.
git read-tree "$base" || fail HEAD

# Repositories inside the clone, without those that git ignores.
find . -path ./.git -prune -o -path ./.hdf -prune -o -name .git -print >"$tmp/found" || fail nested
: >"$tmp/nested"
set --
while IFS= read -r d; do
  d=${d%/.git}; d=${d#./}
  git check-ignore -q -- "$d"
  case $? in
    0) ;;
    1)
      printf '%s\n' "$d" >>"$tmp/nested" || fail nested
      # git add fails on a repository without a commit; one in HEAD has them.
      git ls-files --error-unmatch -- ":(literal)$d" >/dev/null 2>&1 || set -- "$@" ":(exclude,literal)$d"
      ;;
    *) fail "nested $d" ;;
  esac
done <"$tmp/found"
# The commits of submodules are here, not in their folders.
if [ -d .git/modules ]; then echo .git/modules >>"$tmp/nested" || fail nested; fi
if [ -s "$tmp/nested" ]; then tar -czf "$out.partial/nested.tar.gz" -T "$tmp/nested" || fail nested; fi

git add -A -- . "$@" || fail files
git diff --cached --quiet "$base"
case $? in
  0) ;;
  1) git diff --cached --binary "$base" >"$out.partial/changes.patch" && [ -s "$out.partial/changes.patch" ] || fail changes ;;
  *) fail changes ;;
esac

# What was staged and is no longer in the files.
if [ -e "$src/index" ]; then
  cp "$src/index" "$tmp/index" || fail index
  unmerged=$(GIT_INDEX_FILE=$tmp/index git ls-files --unmerged) || fail index
  if [ -z "$unmerged" ]; then
    staged=$(GIT_INDEX_FILE=$tmp/index git write-tree) || fail index
    files=$(git write-tree) && old=$(git rev-parse "$base^{tree}") || fail index
    if [ "$staged" != "$old" ] && [ "$staged" != "$files" ]; then
      c=$(git commit-tree ${head:+-p HEAD} -m staged "$staged") && git update-ref refs/hdf/staged "$c" || fail index
    fi
  fi
fi
stashes=$(git stash list --format=%H) || fail stash
n=0
for s in $stashes; do git update-ref "refs/hdf/stash-$n" "$s" || fail stash; n=$((n + 1)); done
for h in "$src"/worktrees/*/HEAD; do
  [ -e "$h" ] || continue
  read -r s <"$h" || fail worktree
  case $s in "ref: "*) ;; *) git update-ref "refs/hdf/worktree-$n" "$s" || fail worktree; n=$((n + 1)) ;; esac
done
# What a rebase or a merge that did not end put aside.
for h in "$src"/rebase-merge/autostash "$src"/rebase-apply/autostash "$src"/MERGE_AUTOSTASH "$src"/worktrees/*/rebase-merge/autostash "$src"/worktrees/*/rebase-apply/autostash "$src"/worktrees/*/MERGE_AUTOSTASH; do
  [ -e "$h" ] || continue
  read -r s <"$h" || fail autostash
  git update-ref "refs/hdf/autostash-$n" "$s" || fail autostash
  n=$((n + 1))
done
commits=$(git log -1 --format=%h $head '--exclude=refs/remotes/*' --all --not --remotes) || fail commits
if [ -n "$commits" ]; then
  git bundle create -q "$out.partial/commits.bundle" $head '--exclude=refs/remotes/*' --all --not --remotes || fail commits
fi
branch=$(git branch --show-current) || fail branch
if ! rmdir "$out.partial" 2>/dev/null; then
  mv "$out.partial" "$out" || fail output
  for f in commits.bundle changes.patch nested.tar.gz; do [ ! -e "$out/$f" ] || echo "saved $f"; done
fi
rm -rf "$tmp"
echo "branch $branch"`

var (
	branchRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/#+-]*$`)
	savedFiles = []string{"commits.bundle", "changes.patch", "nested.tar.gz"}
)

// save keeps the agent's unpushed work in the environment's output folder.
func (s *composeStack) save(ctx context.Context, end *agentenv.Ended) error {
	if _, err := os.Stat(filepath.Join(s.env.Workspace, ".git")); err != nil {
		return fmt.Errorf("the clone has no .git: %w", err)
	}
	if err := s.hasImage(ctx); err != nil {
		return err
	}
	out, err := s.tool(ctx, "agente", []string{"-v", s.env.Workspace + ":/workspace:ro", "-v", s.env.Output() + ":/out"}, saveScript)
	if err != nil {
		return err
	}
	for _, l := range strings.Split(out, "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(l), " ")
		switch {
		case k == "branch" && branchRE.MatchString(v):
			end.Branch = v
		case k == "saved" && slices.Contains(savedFiles, v):
			end.Saved = append(end.Saved, v)
		}
	}
	return nil
}

func (s *composeStack) hasImage(ctx context.Context) error {
	if _, err := s.engine(ctx, "image", "inspect", "--format", "{{.Id}}", s.image()); err != nil {
		return fmt.Errorf("the agent's image %s is not in the engine: %w", s.image(), err)
	}
	return nil
}

// Finish ends the environment and saves the agent's unpushed work.
func (s *composeStack) Finish(ctx context.Context, reason string, exit int) error {
	return s.finish(ctx, reason, exit, false)
}

// finish stops the agent, saves its unpushed work (unless drop), destroys
// everything the environment created on this machine, checks that nothing is
// left, records the end and releases the lock. When it fails it says why in
// the state, and the next try goes on where it stopped.
func (s *composeStack) finish(ctx context.Context, reason string, exit int, drop bool) error {
	err := s.destroy(ctx, agentenv.Ended{Reason: reason, Exit: exit}, drop)
	if err != nil {
		s.env.Problem, s.env.ProblemAt, s.env.ProblemDrop = err.Error(), time.Now(), drop
		return errors.Join(err, s.env.Save())
	}
	s.env = nil
	s.lock.Release()
	return nil
}

// ids lists what the engine has of the environment.
func (s *composeStack) ids(ctx context.Context, list ...string) ([]string, error) {
	out, err := s.engine(ctx, append(list, "--filter", s.label())...)
	return strings.Fields(out), err
}

func (s *composeStack) destroy(ctx context.Context, end agentenv.Ended, drop bool) error {
	env := s.env
	if now := s.engineID(); env.Engine != "" && now != "" && now != env.Engine && !drop {
		return fmt.Errorf("another container engine has the environment %s: use that engine again, then run hdf agent down. If it no longer exists, copy what you need from %s and run hdf agent down --drop-work", env.ID, env.Workspace)
	}
	// By label, not with the compose file: the developer's checkout may be on
	// another branch now, with other services or none.
	up, err := s.ids(ctx, "ps", "-q")
	if err != nil {
		return fmt.Errorf("the container engine does not answer: %w", err)
	}
	if len(up) > 0 {
		if _, err := s.engine(ctx, append([]string{"stop", "--time", "10"}, up...)...); err != nil {
			return fmt.Errorf("stop the agent: %w", err)
		}
	}
	if env.End == nil {
		if env.OwnClone && env.Started {
			if drop {
				end.Dropped = true
			} else if err := s.save(ctx, &end); err != nil {
				return fmt.Errorf("cannot save the agent's unpushed work of %s, so nothing is deleted: %w\nhdf agent down --drop-work deletes it without saving", env.Workspace, err)
			}
		}
		env.End = &end
		if err := env.Save(); err != nil {
			env.End = nil
			return err
		}
	}
	for _, k := range []struct{ list, remove []string }{
		{[]string{"ps", "-aq"}, []string{"rm", "--force", "--volumes"}}, // --volumes: only their unnamed ones
		{[]string{"volume", "ls", "-q"}, []string{"volume", "rm"}},
		{[]string{"network", "ls", "-q"}, []string{"network", "rm"}},
	} {
		have, err := s.ids(ctx, k.list...)
		if err != nil {
			return err
		}
		if len(have) == 0 {
			continue
		}
		if _, err := s.engine(ctx, append(k.remove, have...)...); err != nil {
			return fmt.Errorf("%s: %w", strings.Join(k.remove, " "), err)
		}
		if have, err = s.ids(ctx, k.list...); err != nil || len(have) > 0 {
			return errors.Join(fmt.Errorf("the environment still has %s", strings.Join(have, " ")), err)
		}
	}
	// The next environment cleans the login's volume too, before its agent
	// starts: without the image there is nothing to clean it with now.
	if s.hasImage(ctx) == nil {
		if err := s.cleanLogin(ctx); err != nil {
			return err
		}
	}
	if err := env.RemoveFolder(); err != nil {
		// On Linux the agent's files can belong to the container's user.
		if _, terr := s.tool(ctx, "root", []string{"-v", env.Workspace + ":/w"}, "find /w -mindepth 1 -delete"); terr != nil {
			return fmt.Errorf("delete the agent's clone: %w", err)
		}
		if err := env.RemoveFolder(); err != nil {
			return fmt.Errorf("delete the agent's clone: %w", err)
		}
	}
	if env.Role == agentenv.LoginRole {
		if err := os.RemoveAll(env.Output()); err != nil {
			return err
		}
	} else {
		if err := env.RecordDestroyed(time.Now(), *env.End); err != nil {
			return err
		}
		s.tell(env, env.End)
	}
	return env.Forget()
}

// tell says where the work is that the agent did not push.
func (s *composeStack) tell(env *agentenv.Env, end *agentenv.Ended) {
	if len(end.Saved) > 0 {
		s.say("the agent had work it did not push: saved in %s (%s)", filepath.Join(env.Output(), "unpushed"), strings.Join(end.Saved, ", "))
	}
	if end.Dropped {
		s.say("the agent's unpushed work was not saved (--drop-work)")
	}
}

// Down ends the project's environment, whoever manages it. When a supervisor
// does, it asks it and waits.
func (s *composeStack) Down(ctx context.Context, drop bool, wait time.Duration) error {
	var asked time.Time
	var env *agentenv.Env
	for {
		lock, err := agentenv.TryLock(s.name)
		if err == nil {
			s.lock = lock
			defer lock.Release()
			break
		}
		if !errors.Is(err, agentenv.ErrBusy) {
			return err
		}
		cur, err := agentenv.Load(s.name)
		if err != nil {
			return err
		}
		switch {
		case env != nil && (cur == nil || cur.ID != env.ID):
			return s.downDone(env)
		case cur == nil:
			return agentenv.ErrBusy
		case env == nil && !cur.Supervised:
			return fmt.Errorf("another hdf command is creating or ending %s: wait for it, or end it with Ctrl-C there", cur.ID)
		case env == nil:
			env, asked = cur, time.Now()
			if err := cur.RequestStop(drop); err != nil {
				return err
			}
		case cur.ProblemAt.After(asked) && (cur.ProblemDrop || !drop):
			return errors.New(cur.Problem)
		case time.Since(asked) > wait:
			return fmt.Errorf("the environment %s did not end in %s; hdf still tries: see %s", env.ID, wait, agentenv.SupervisorLog(s.name))
		}
		if err := sleep(ctx, 300*time.Millisecond); err != nil {
			return err
		}
	}
	var err error
	if s.env, err = agentenv.Load(s.name); err != nil {
		return err
	}
	if s.env == nil {
		if env != nil {
			return s.downDone(env)
		}
		s.say("no agent environment runs")
		// The stack of an earlier hdf; its volumes stay.
		_, err := s.engine(ctx, s.e.ComposeArgs("-p", "hdf-"+s.name, "down")...)
		return err
	}
	env = s.env
	if err := s.finish(ctx, agentenv.Stopped, -1, drop); err != nil {
		return err
	}
	s.say("environment %s destroyed", env.ID)
	return nil
}

// downDone reports an environment that its supervisor destroyed.
func (s *composeStack) downDone(env *agentenv.Env) error {
	end, err := agentenv.FindEnded(s.name, env.ID)
	if err != nil {
		return err
	}
	if end != nil {
		s.tell(env, end)
	}
	s.say("environment %s destroyed", env.ID)
	return nil
}

// Current is the environment this process created or found.
func (s *composeStack) Current() *agentenv.Env { return s.env }

// Problem is why hdf cannot destroy the environment, "" without a problem.
func (s *composeStack) Problem(id string) string {
	if env, err := agentenv.Load(s.name); err == nil && env != nil && env.ID == id {
		return env.Problem
	}
	return ""
}

// Ended returns the end of an environment, nil while it exists. An
// environment that nobody manages any more is an error.
func (s *composeStack) Ended(id string) (*agentenv.Ended, error) {
	end, err := agentenv.FindEnded(s.name, id)
	if end != nil || err != nil {
		return end, err
	}
	lock, err := agentenv.TryLock(s.name)
	if err != nil {
		return nil, nil // its supervisor works
	}
	lock.Release()
	if end, err := agentenv.FindEnded(s.name, id); end != nil || err != nil {
		return end, err
	}
	return nil, fmt.Errorf("the supervisor of %s stopped before the end: see %s, then run hdf agent down", id, agentenv.SupervisorLog(s.name))
}

// Seed loads the project's test data into the environment (hdf/agent/seed).
func (s *composeStack) Seed(ctx context.Context, args ...string) error {
	if s.env == nil {
		return errors.New("no agent environment runs: start it with hdf agent up, or load the data with hdf agent run --seed")
	}
	g := &pack.Project{R: sys.Exec{}, Out: s.out, Engine: s.e}
	return g.Seed(ctx, pack.SeedOptions{Name: s.name, Dir: s.dir, Args: args, Env: s.vars()})
}

// Merged asks the forge whether the pull request of branch is merged into
// base, with the agent's token. It runs only the forge's tool, in a container
// with no project file: the environment that made the branch is gone.
func (s *composeStack) Merged(ctx context.Context, branch, base string) (bool, error) {
	key, err := pack.ForgeToken(s.setup.Forge)
	if err != nil {
		return false, err
	}
	local, err := config.ReadEnv(s.envFile)
	if err != nil {
		return false, err
	}
	keys, err := config.ReadEnv(local.Values["HDF_AGENT_ENV"])
	if err != nil {
		return false, err
	}
	repo := s.setup.Repo
	if repo == "" || repo == "REQUIRED" {
		if repo, err = (sys.Exec{}).Run(ctx, nil, "git", "-C", s.dir, "remote", "get-url", "origin"); err != nil {
			return false, err
		}
	}
	cmd := s.cmd(ctx, s.e.Bin, "run", "--rm", "--pull", "never", "--cap-drop", "ALL", "--user", "agente", "-w", "/tmp", "-e", key, "--entrypoint", "gh", s.image(),
		"pr", "list", "-R", strings.TrimSpace(repo), "--head", branch, "--base", base, "--state", "merged", "--json", "number", "--jq", "length")
	cmd.Env = append(cmd.Env, key+"="+keys.Values[key])
	out, err := s.output(cmd)
	n := strings.TrimSpace(out)
	return n != "" && n != "0", err
}

// Login signs the agent's Claude Code in, behind the agent's firewall, with
// an empty folder in place of the project.
func (s *composeStack) Login(ctx context.Context) error {
	if m := s.setup.Limits.Missing(); len(m) > 0 {
		return fmt.Errorf("set isolation.limits (%s) in hdf/profile.yml first", strings.Join(m, ", "))
	}
	if s.setup.AgentAuth != config.AuthSession {
		return fmt.Errorf("isolation.agent_auth is %s: hdf agent login goes with %s", s.setup.AgentAuth, config.AuthSession)
	}
	if err := s.claim(ctx); err != nil {
		return err
	}
	env, err := agentenv.New(s.name, s.dir, agentenv.LoginRole, "", 1, true, time.Now())
	if err != nil {
		s.lock.Release()
		return err
	}
	if err := s.adopt(&env); err != nil {
		return err
	}
	err = s.login(ctx)
	return errors.Join(err, s.Finish(context.WithoutCancel(ctx), agentenv.Completed, -1))
}

func (s *composeStack) login(ctx context.Context) error {
	for _, d := range []string{filepath.Join(s.env.Workspace, ".git", "hooks"), s.env.Output()} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	if err := s.base(ctx); err != nil {
		return err
	}
	if err := s.run(ctx, "build"); err != nil {
		return err
	}
	if err := s.cleanLogin(ctx); err != nil {
		return err
	}
	s.say("sign in with the Claude account that works on this project; the login stays in the agent's volume")
	return s.run(ctx, "run", "--rm", "--no-deps", "agent", "claude", "auth", "login")
}

// HostPath shows a path of the container's .hdf folder as the developer sees it.
func (s *composeStack) HostPath(env *agentenv.Env, path string) string {
	return filepath.Join(env.Output(), strings.TrimPrefix(path, "/workspace/.hdf/"))
}
