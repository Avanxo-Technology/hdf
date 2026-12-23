package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Avanxo-Technology/hdf/cli/internal/agentenv"
	"github.com/Avanxo-Technology/hdf/cli/internal/config"
	"github.com/Avanxo-Technology/hdf/cli/internal/engine"
	"github.com/Avanxo-Technology/hdf/cli/internal/pack"
	"github.com/Avanxo-Technology/hdf/cli/internal/sys"
)

// fakeDocker records each call, and answers from files in its folder: ps (the
// agent runs), state (the session), exec-fails, left (a volume that cannot be
// removed), save-fails, no-image, down (the engine does not answer).
const fakeDocker = `#!/bin/sh
FAKE=$(dirname "$0")
echo "$*" >>"$FAKE/calls"
[ -f "$FAKE/down" ] && exit 1
case "$*" in
  *service=hdf-keys*) [ -f "$FAKE/no-keys" ] || echo k1 ;;
  "ps -q"*status=running*) [ -f "$FAKE/ps" ] && echo c1 ;;
  info*) cat "$FAKE/engine" 2>/dev/null ;;
  "image inspect"*) [ -f "$FAKE/no-image" ] && exit 1 ;;
  *hdf-status*) [ -f "$FAKE/exec-fails" ] && exit 1; cat "$FAKE/state" ;;
  *"bundle create"*) [ -f "$FAKE/save-fails" ] && exit 1; echo "saved commits.bundle"; echo "branch feature/x" ;;
  "volume ls -q --filter"*) cat "$FAKE/left" 2>/dev/null ;;
esac
exit 0
`

// testStack is a stack on a fake engine, with a saved environment whose
// clone exists and whose lock this process holds.
func testStack(t *testing.T) (*composeStack, string, *bytes.Buffer) {
	t.Helper()
	fake, dir := t.TempDir(), t.TempDir()
	t.Setenv("HDF_CONFIG_DIR", t.TempDir())
	bin := filepath.Join(fake, "docker")
	if err := os.WriteFile(bin, []byte(fakeDocker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(config.ProjectDir("site"), 0o700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	s := &composeStack{dir: dir, compose: filepath.Join(dir, "compose.yml"), name: "site", e: engine.Engine{Bin: bin, Compose: []string{"compose"}}, out: &out, errOut: &out,
		setup: config.Setup{AgentWorkspace: config.WorkspaceOwnClone, AgentAuth: config.AuthSession, Limits: config.Limits{Memory: "4g", CPUs: "2", Processes: "512", MaxMinutes: "60"}}}
	lock, err := agentenv.TryLock("site")
	if err != nil {
		t.Fatal(err)
	}
	s.lock = lock
	t.Cleanup(func() { s.lock.Release() })
	env, err := agentenv.New("site", dir, "generator", "ABC-15", 2, true, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	env.Deadline = time.Now().Add(time.Hour)
	env.Log = "/workspace/.hdf/runs/x.log"
	env.Limits, env.Started, env.Supervised = s.setup.Limits, true, true
	if err := os.MkdirAll(filepath.Join(env.Workspace, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := env.Save(); err != nil {
		t.Fatal(err)
	}
	if err := env.RecordCreated(); err != nil {
		t.Fatal(err)
	}
	s.env = &env
	return s, fake, &out
}

func put(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestEnvironmentEndsWithItsSession(t *testing.T) {
	for _, c := range []struct {
		name, state string
		up          bool
		edit        func(*composeStack)
		reason      string
		exit        int
	}{
		{"session ends", "exit 3", true, nil, agentenv.Completed, 3},
		{"session disappears", "gone", true, nil, agentenv.Gone, -1},
		{"container stops", "running", false, nil, agentenv.Gone, -1},
		{"time limit", "running", true, func(s *composeStack) { s.env.Deadline = time.Now().Add(-time.Second) }, agentenv.TimeLimit, 124},
		{"a person stops it", "running", true, func(s *composeStack) { _ = s.env.RequestStop(false) }, agentenv.Stopped, -1},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, fake, _ := testStack(t)
			put(t, fake, "state", c.state+"\n")
			if c.up {
				put(t, fake, "ps", "")
			}
			if c.edit != nil {
				c.edit(s)
			}
			env := *s.env
			if err := s.supervise(context.Background(), time.Millisecond, 5*time.Millisecond); err != nil {
				t.Fatal(err)
			}
			end, err := agentenv.FindEnded("site", env.ID)
			if err != nil || end == nil || end.Reason != c.reason || end.Exit != c.exit || end.Branch != "feature/x" || strings.Join(end.Saved, ",") != "commits.bundle" {
				t.Fatalf("end %+v, %v", end, err)
			}
			if _, err := os.Stat(env.Workspace); !os.IsNotExist(err) {
				t.Fatal("the clone must not stay")
			}
			if cur, _ := agentenv.Load("site"); cur != nil {
				t.Fatalf("still the current environment: %+v", cur)
			}
			// The lock is free: another environment can start.
			lock, err := agentenv.TryLock("site")
			if err != nil {
				t.Fatal(err)
			}
			lock.Release()
			// The work is saved before anything is deleted, and only this
			// environment's stack is deleted.
			calls := get(t, filepath.Join(fake, "calls"))
			save, list := strings.Index(calls, "bundle create"), strings.Index(calls, "volume ls")
			if save < 0 || list < save || strings.Contains(calls, "compose ") {
				t.Fatalf("calls:\n%s", calls)
			}
			for _, l := range strings.Split(calls, "\n") {
				if (strings.HasPrefix(l, "ps ") || strings.HasPrefix(l, "volume ls") || strings.HasPrefix(l, "network ls")) && !strings.Contains(l, "compose.project="+env.Stack) {
					t.Fatalf("a call without this environment's label: %s", l)
				}
			}
			record := get(t, agentenv.RecordFile("site"))
			for _, want := range []string{`"event_type":"environment_created"`, `"event_type":"environment_destroyed"`, `"source":"mechanism"`, `"isolation_level":"standard"`, `"attempt_id":"2","rework":true`} {
				if !strings.Contains(record, want) {
					t.Fatalf("record lacks %s:\n%s", want, record)
				}
			}
		})
	}
}

func TestEnvironmentIsNotRecordedAsDestroyedWhileSomethingIsLeft(t *testing.T) {
	ctx := context.Background()
	s, fake, _ := testStack(t)
	id := s.env.ID
	put(t, fake, "left", "hdf-site-1_db\n")
	if err := s.Finish(ctx, agentenv.Completed, 0); err == nil || !strings.Contains(err.Error(), "hdf-site-1_db") {
		t.Fatalf("got %v", err)
	}
	if end, _ := agentenv.FindEnded("site", id); end != nil {
		t.Fatal("recorded as destroyed")
	}
	if err := os.Remove(filepath.Join(fake, "left")); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(ctx, agentenv.Interrupted, -1); err != nil {
		t.Fatalf("a second try goes on: %v", err)
	}
	// It keeps the first try's result and does not save again.
	end, _ := agentenv.FindEnded("site", id)
	if end == nil || end.Reason != agentenv.Completed || strings.Join(end.Saved, "") != "commits.bundle" {
		t.Fatalf("end %+v", end)
	}
	if n := strings.Count(get(t, filepath.Join(fake, "calls")), "bundle create"); n != 1 {
		t.Fatalf("saved %d times", n)
	}
}

func TestEnvironmentKeepsWorkItCannotSave(t *testing.T) {
	for name, breakIt := range map[string]func(s *composeStack, fake string){
		"git fails":     func(_ *composeStack, fake string) { put(t, fake, "save-fails", "") },
		"no image":      func(_ *composeStack, fake string) { put(t, fake, "no-image", "") },
		"no .git":       func(s *composeStack, _ string) { _ = os.Remove(filepath.Join(s.env.Workspace, ".git")) },
		"engine is off": func(_ *composeStack, fake string) { put(t, fake, "down", "") },
	} {
		t.Run(name, func(t *testing.T) {
			s, fake, _ := testStack(t)
			breakIt(s, fake)
			ws, id := s.env.Workspace, s.env.ID
			if err := s.Finish(context.Background(), agentenv.Completed, 0); err == nil {
				t.Fatal("it must fail")
			}
			if _, err := os.Stat(ws); err != nil {
				t.Fatal("the clone with unsaved work must stay")
			}
			if cur, _ := agentenv.Load("site"); cur == nil || cur.Problem == "" || cur.End != nil {
				t.Fatalf("state %+v", cur)
			}
			s.lock.Release()
			_ = os.Remove(filepath.Join(fake, "down"))
			if err := s.Down(context.Background(), true, time.Second); err != nil {
				t.Fatal(err)
			}
			if end, _ := agentenv.FindEnded("site", id); end == nil || !end.Dropped {
				t.Fatalf("the record must say that the work was dropped: %+v", end)
			}
			if _, err := os.Stat(ws); !os.IsNotExist(err) {
				t.Fatal("--drop-work destroys it")
			}
		})
	}
}

// The checkout can be on a branch without hdf's files when the end comes.
func TestDownWithoutTheCheckoutsFiles(t *testing.T) {
	s, _, _ := testStack(t)
	s.lock.Release()
	o, err := openStack("site", s.out, s.errOut)
	if err != nil {
		t.Fatal(err)
	}
	o.e = s.e
	if err := o.Down(context.Background(), false, time.Second); err != nil {
		t.Fatal(err)
	}
	if cur, _ := agentenv.Load("site"); cur != nil {
		t.Fatal("still there")
	}
}

// Down with a live supervisor: it reports why the end failed, and
// --drop-work reaches the supervisor.
func TestDownAsksTheSupervisor(t *testing.T) {
	s, fake, _ := testStack(t)
	put(t, fake, "ps", "")
	put(t, fake, "state", "running\n")
	put(t, fake, "save-fails", "")
	id := s.env.ID
	done := make(chan error, 1)
	go func() { done <- s.supervise(context.Background(), time.Millisecond, 20*time.Millisecond) }()
	var out bytes.Buffer
	person := &composeStack{name: "site", e: s.e, out: &out, errOut: &out}
	if err := person.Down(context.Background(), false, 10*time.Second); err == nil || !strings.Contains(err.Error(), "--drop-work") {
		t.Fatalf("got %v", err)
	}
	if err := person.Down(context.Background(), true, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if end, _ := agentenv.FindEnded("site", id); end == nil || end.Reason != agentenv.Stopped || !end.Dropped {
		t.Fatalf("end %+v", end)
	}
}

// A busy engine is no sign that the session ended.
// The agent cannot work without its keys, but a session that ended has its
// own result.
func TestSupervisorEndsWithoutTheKeys(t *testing.T) {
	for state, want := range map[string]string{"running": agentenv.Gone, "exit 0": agentenv.Completed} {
		s, fake, _ := testStack(t)
		put(t, fake, "ps", "")
		put(t, fake, "no-keys", "")
		put(t, fake, "state", state)
		s.env.Keys, s.env.Log = "[]", "x.jsonl"
		s.env.Deadline = time.Now().Add(5 * time.Second)
		if reason, _ := s.awaitEnd(context.Background(), time.Millisecond, 5*time.Millisecond); reason != want {
			t.Errorf("%s: ended: %s, want %s", state, reason, want)
		}
	}
}

func TestSupervisorIgnoresFailedChecks(t *testing.T) {
	s, fake, _ := testStack(t)
	put(t, fake, "ps", "")
	put(t, fake, "exec-fails", "")
	s.env.Deadline = time.Now().Add(700 * time.Millisecond)
	if reason, _ := s.awaitEnd(context.Background(), time.Millisecond, 5*time.Millisecond); reason != agentenv.TimeLimit {
		t.Fatalf("ended: %s", reason)
	}
}

func TestStopRequestIsForOneEnvironment(t *testing.T) {
	s, _, _ := testStack(t)
	old := *s.env
	old.ID = "generator-earlier"
	if err := old.RequestStop(true); err != nil {
		t.Fatal(err)
	}
	if asked, _ := s.env.StopRequested(); asked {
		t.Fatal("a request for an earlier environment must not count")
	}
}

func TestEnvironmentNeverDeletesTheCheckout(t *testing.T) {
	s, _, _ := testStack(t)
	s.env.OwnClone, s.env.Workspace = false, s.dir
	put(t, s.dir, "code.go", "package x\n")
	if err := s.Finish(context.Background(), agentenv.Completed, 0); err != nil {
		t.Fatal(err)
	}
	get(t, filepath.Join(s.dir, "code.go"))
}

func TestClaim(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testStack(t)
	// Another process holds the lock.
	other := *s
	if err := other.claim(ctx); err == nil || !strings.Contains(err.Error(), "an agent environment is in use: "+s.env.ID) {
		t.Fatalf("in use: %v", err)
	}
	// hdf was cut off and the container is gone: the next start cleans.
	id := s.env.ID
	s.lock.Release()
	if err := s.claim(ctx); err != nil {
		t.Fatal(err)
	}
	if end, _ := agentenv.FindEnded("site", id); end == nil || end.Reason != agentenv.Interrupted {
		t.Fatalf("end %+v", end)
	}
	if s.env != nil {
		t.Fatal("no environment after cleaning")
	}
	if _, err := agentenv.TryLock("site"); !errors.Is(err, agentenv.ErrBusy) {
		t.Fatalf("claim holds the lock: %v", err)
	}
}

func TestAbortReturnsTheReason(t *testing.T) {
	s, _, _ := testStack(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	id := s.env.ID
	if err := s.Abort(ctx, errors.New("no base branch")); err == nil || err.Error() != "no base branch" {
		t.Fatalf("got %v", err)
	}
	if end, _ := agentenv.FindEnded("site", id); end == nil || end.Reason != agentenv.NotStarted {
		t.Fatalf("Ctrl-C must not stop the cleaning: %+v", end)
	}
}

// The script that saves the agent's work, on real git repositories.
func TestSaveScript(t *testing.T) {
	root := t.TempDir()
	sh := func(script string) string {
		t.Helper()
		cmd := exec.Command("sh", "-c", script)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.test", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.test")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", script, err, out)
		}
		return string(out)
	}
	sh(`git init -q -b main dev && cd dev && echo a >a && git add a && git commit -qm a && echo .hdf/ >.gitignore && git add .gitignore && git commit -qm b
git clone -q . ../ws && cd ../ws && git update-ref refs/remotes/hdf/start HEAD && mkdir -p .hdf ../out && echo log >.hdf/log`)
	save := strings.NewReplacer("/workspace", filepath.Join(root, "ws"), "/out/unpushed", filepath.Join(root, "out", "unpushed")).Replace(saveScript)
	if out := sh(save); out != "branch main\n" {
		t.Fatalf("nothing to save: %q", out)
	}
	sh(`cd ws && git switch -qc feature/x && echo b >b && git add b && git commit -qm work && echo s >>a && git stash -q && echo c >c
git init -q nested && cd nested && echo n >n && git add n && git commit -qm nested && echo dirty >d`)
	if out := sh(save); out != "saved commits.bundle\nsaved changes.patch\nsaved nested.tar.gz\nbranch feature/x\n" {
		t.Fatalf("saved: %q", out)
	}
	if out := sh(`cd dev && git fetch -q ../out/unpushed/commits.bundle feature/x && git show --stat --format=%s FETCH_HEAD; git fetch -q ../out/unpushed/commits.bundle 'refs/hdf/stash-0' && git show FETCH_HEAD:a; cat ../out/unpushed/changes.patch; tar -tzf ../out/unpushed/nested.tar.gz`); !strings.Contains(out, "work") || !strings.Contains(out, "a\ns\n") || !strings.Contains(out, "+c") || !strings.Contains(out, "nested/d") || strings.Contains(out, ".hdf/log") {
		t.Fatalf("restored: %s", out)
	}
	// A clone that git cannot read is not a clone without work.
	for _, f := range []string{"index", "HEAD"} {
		path := filepath.Join(root, "ws", ".git", f)
		good := get(t, path)
		put(t, filepath.Dir(path), f, "damaged")
		cmd := exec.Command("sh", "-c", save)
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("a damaged %s must fail: %s", f, out)
		}
		put(t, filepath.Dir(path), f, good)
	}
}

// Nothing that an agent leaves in its clone hides work from the script.
func TestSaveScriptReadsPastTheClonesSettings(t *testing.T) {
	const patch, bundle, nested = "changes.patch", "commits.bundle", "nested.tar.gz"
	for name, c := range map[string]struct {
		do    string
		saved string
		want  string // in the restored checkout
	}{
		"untracked files hidden":   {`git config status.showUntrackedFiles no && echo work >new`, patch, "new"},
		"assume unchanged":         {`git update-index --assume-unchanged a && echo work >a`, patch, "a"},
		"skip worktree":            {`git update-index --skip-worktree a && echo work >a`, patch, "a"},
		"another work tree":        {`mkdir ../else && git config core.worktree "$PWD/../else" && echo work >a`, patch, "a"},
		"external diff":            {`git config diff.external true && echo work >a`, patch, "a"},
		"colors and no prefix":     {`git config color.ui always && git config diff.noprefix true && echo work >a`, patch, "a"},
		"hidden by info/exclude":   {`echo new >.git/info/exclude && echo work >new`, patch, "new"},
		"a filter":                 {`git config filter.x.clean true && echo '* filter=x' >.gitattributes && echo work >a`, patch, "a"},
		"commit on a tag":          {`git switch -q --detach && echo work >a && git commit -qam w && git tag t && git switch -q main`, bundle, "refs/tags/t"},
		"detached worktree":        {`git worktree add -q --detach ../wt && cd ../wt && echo work >a && git commit -qam w`, bundle, "refs/hdf/worktree-0"},
		"staged, then changed":     {`echo work >a && git add a && git restore --source=HEAD --worktree a`, bundle, "refs/hdf/staged"},
		"packed refs":              {`git switch -qc x && echo work >a && git commit -qam w && git pack-refs --all`, bundle, "refs/heads/x"},
		"nested, committed link":   {`git init -q n && cd n && echo work >f && git add f && git commit -qm n && cd .. && git add n 2>/dev/null && git commit -qm link && git push -q origin main`, nested, "n/f"},
		"nested, link then edited": {`git init -q n && cd n && echo old >f && git add f && git commit -qm n && cd .. && git add n 2>/dev/null && git commit -qm link && git push -q origin main && echo work >n/f`, nested, "n/f"},
		"nested, forced in":        {`git init -q deps/n && cd deps/n && echo work >f && git add f && git commit -qm n && cd ../.. && git add -f deps/n 2>/dev/null && git commit -qm link && git push -q origin main`, nested, "deps/n/f"},
		"submodule's other branch": {`git init -q -b main ../lib && git -C ../lib commit -q --allow-empty -m l && git -c protocol.file.allow=always submodule --quiet add ../lib sub && git commit -qm sub && git push -q origin main && cd sub && git switch -qc x && echo work >f && git add f && git commit -qm w && git switch -q main`, nested, "$(git --git-dir=.git/modules/sub cat-file -e x:f && git --git-dir=.git/modules/sub show x:f >sub-f; echo sub-f)"},
		"rebase autostash":         {`echo one >b && git add b && git commit -qm b && git switch -qc x HEAD~1 && echo two >b && git add b && git commit -qm b2 && echo work >a && ! git rebase -q --autostash main 2>/dev/null`, "", "refs/hdf/autostash-0"},
		"new branch, no commit":    {`git switch -q --orphan x && echo work >new`, patch, "new"},
		"nested without a commit":  {`git init -q n && echo work >n/f`, nested, "n/f"},
		"nested and ignored":       {`mkdir -p deps && git init -q deps/n`, "", ""},
		"developer's tag":          {`true`, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			sh := func(script string) string {
				t.Helper()
				cmd := exec.Command("sh", "-c", "set -e\n"+script)
				cmd.Dir = root
				cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.test", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.test")
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("%s: %v\n%s", script, err, out)
				}
				return string(out)
			}
			sh(`git init -q -b main dev && cd dev && echo a >a && printf '.hdf/\ndeps/\n' >.gitignore && git add . && git commit -qm a
git switch -q --detach && git commit -q --allow-empty -m old && git tag old && git switch -q main
git init -q --bare ../origin.git && git push -q ../origin.git main && mkdir ../out`)
			ws := filepath.Join(root, "ws")
			if err := pack.CloneWorkspace(context.Background(), sys.Exec{}, filepath.Join(root, "dev"), ws); err != nil {
				t.Fatal(err)
			}
			sh("cd ws && git remote set-url origin ../origin.git && git fetch -q\n" + c.do)
			out := sh(strings.NewReplacer("/workspace", ws, "/out/unpushed", filepath.Join(root, "out", "unpushed")).Replace(saveScript))
			saved := ""
			for _, l := range strings.Split(out, "\n") {
				if f, ok := strings.CutPrefix(l, "saved "); ok {
					saved += f
				}
			}
			if strings.HasPrefix(c.want, "refs/hdf/autostash") {
				// The stopped rebase also leaves conflict marks in the files.
				if got := sh(`cd dev && git fetch -q ../out/unpushed/commits.bundle ` + c.want + ` && git show FETCH_HEAD:a`); got != "work\n" {
					t.Fatalf("restored %q", got)
				}
				return
			}
			if saved != c.saved {
				t.Fatalf("saved %q, want %q\n%s", saved, c.saved, out)
			}
			got := "work\n"
			switch c.saved {
			case patch:
				got = sh(`cd dev && git apply ../out/unpushed/changes.patch && cat ` + c.want)
			case bundle:
				got = sh(`cd dev && git fetch -q ../out/unpushed/commits.bundle ` + c.want + ` && git show FETCH_HEAD:a`)
			case nested:
				got = sh(`cd dev && tar -xzf ../out/unpushed/nested.tar.gz && cat ` + c.want)
			}
			if got != "work\n" {
				t.Fatalf("restored %q", got)
			}
		})
	}
}

func TestAnotherEngineDestroysNothing(t *testing.T) {
	s, fake, _ := testStack(t)
	s.env.Engine = s.e.Name + " first"
	put(t, fake, "engine", "second\n")
	ws := s.env.Workspace
	if err := s.Finish(context.Background(), agentenv.Completed, 0); err == nil || !strings.Contains(err.Error(), "another container engine") {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(ws); err != nil {
		t.Fatal("the clone must stay")
	}
	put(t, fake, "engine", "first\n")
	if err := s.Finish(context.Background(), agentenv.Completed, 0); err != nil {
		t.Fatal(err)
	}
}

func TestDownDuringCreation(t *testing.T) {
	s, _, _ := testStack(t)
	s.env.Supervised = false
	if err := s.env.Save(); err != nil {
		t.Fatal(err)
	}
	person := &composeStack{name: "site", e: s.e, out: s.out, errOut: s.errOut}
	if err := person.Down(context.Background(), false, time.Second); err == nil || !strings.Contains(err.Error(), "Ctrl-C") {
		t.Fatalf("got %v", err)
	}
	if asked, _ := s.env.StopRequested(); asked {
		t.Fatal("it must leave no request behind")
	}
}

// TestSessionOnDocker runs a session to its end on a real engine, in the
// project that test/e2e.sh set up (HDF_E2E_PROJECT). Claude has a token that
// is not valid, so the session ends with an error.
func TestSessionOnDocker(t *testing.T) {
	dir := os.Getenv("HDF_E2E_PROJECT")
	if dir == "" {
		t.Skip("test/e2e.sh sets HDF_E2E_PROJECT")
	}
	ctx := context.Background()
	var out bytes.Buffer
	s, err := newComposeStack(dir, &out, &out)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Up(ctx, "evaluator", "ABC-15", 1); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	env := *s.env
	defer func() {
		if s.env != nil {
			_ = s.Finish(ctx, agentenv.Interrupted, -1)
		}
	}()
	inside := func(script string) string {
		t.Helper()
		o, err := s.Compose(ctx, "exec", "-T", "-u", "agente", "-w", "/workspace", "agent", "sh", "-c", script)
		if err != nil {
			t.Fatalf("%s: %v\n%s", script, err, &out)
		}
		return strings.TrimSpace(o)
	}
	// An origin that is ahead of the developer's checkout.
	inside(`git clone -q --bare . /tmp/origin.git && git clone -q /tmp/origin.git /tmp/other && cd /tmp/other && git switch -q -c development && echo n >new.txt && git add new.txt && git commit -q -m new && git push -q origin development && cd /workspace && git remote set-url origin /tmp/origin.git`)
	r := &agentRun{Out: &out, Stack: s, Setup: s.setup, Dir: dir}
	r.Setup.QABranches = []string{"development"}
	if err := r.updateClone(ctx); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if got := inside(`test -f new.txt && git for-each-ref --format='%(refname:short)' refs/heads`); got != "development" {
		t.Fatalf("local branches %q", got)
	}
	log := runsDir + "/ABC-15-evaluator.log"
	if _, err := s.Compose(ctx, "exec", "-d", "-u", "agente", "-w", "/workspace", "agent", "sh", "-c", startScript, "hdf-run", log, "say ok", "default"); err != nil {
		t.Fatal(err)
	}
	if err := s.Started(log); err != nil {
		t.Fatal(err)
	}
	c, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if err := s.supervise(c, 200*time.Millisecond, 2*time.Second); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	end, err := agentenv.FindEnded(env.Project, env.ID)
	if err != nil || end == nil || end.Reason != agentenv.Completed || end.Exit < 1 || end.Branch != "development" || len(end.Saved) != 0 {
		t.Fatalf("end %+v, %v\n%s", end, err, &out)
	}
	if text := get(t, s.HostPath(&env, log)); text == "" {
		t.Fatal("the log must outlive the environment")
	}
}

// Compose gives a service any variable that it names.
func TestEngineEnvironLeavesThePersonsKeysOut(t *testing.T) {
	got := engineEnviron([]string{"PATH=/bin", "HDF_PLANE_TOKEN=x", "GH_TOKEN=x", "DOCKER_HOST=unix:///s", "DOCKER_AUTH_CONFIG=x", "https_proxy=p", "LC_ALL=C"})
	if want := []string{"PATH=/bin", "DOCKER_HOST=unix:///s", "https_proxy=p", "LC_ALL=C"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
