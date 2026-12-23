package pack

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
	"github.com/Avanxo-Technology/hdf/cli/internal/sys"
	"github.com/Avanxo-Technology/hdf/cli/tracker"
)

// runner uses real git, records docker calls and answers claude with
// plugins.
type runner struct {
	docker    [][]string
	dockerErr error
	plugins   string
}

func (r *runner) Run(ctx context.Context, stdin io.Reader, name string, args ...string) (string, error) {
	switch name {
	case "docker":
		r.docker = append(r.docker, args)
		return "", r.dockerErr
	case "claude":
		return r.plugins, nil
	}
	return sys.Exec{}.Run(ctx, stdin, name, args...)
}

// agentCompose is a project's hdf/agent/compose.yml with one service.
const testAgentCompose = `services:
  db:
    image: postgres:17
    environment: { POSTGRES_PASSWORD: agent-only }
    volumes: [db-data:/var/lib/postgresql/data]
volumes:
  db-data: {}
  cache: {}
x-hdf-agent:
  port: 8080
  environment: { DATABASE_URL: "postgres://postgres:agent-only@db:5432/postgres", APP_URL: "http://localhost:${HDF_APP_PORT}" }
  volumes: ["cache:/home/agente/.cache/tool"]
  depends_on: [db]
  prepare: [tool, fetch]
`

// agentProject is a git repository with the project's agent files and a
// .env of the developer.
func agentProject(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	files := map[string]string{
		agentDockerfile: "ARG HDF_AGENT_BASE\nFROM ${HDF_AGENT_BASE}\nRUN true\n",
		agentCompose:    testAgentCompose,
		agentSeed:       "#!/bin/sh\necho \"seed $HDF_PROJECT $(basename \"$HDF_COMPOSE_FILE\") $HDF_ENGINE $*\"\n",
		".gitignore":    ".env\n",
		".env":          "S3_SECRET=real-secret\n",
	}
	for f, c := range files {
		p := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0o644)
		if f == agentSeed {
			mode = 0o755
		}
		if err := os.WriteFile(p, []byte(c), mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range [][]string{
		{"init", "-q", "-b", "main"}, {"add", "-A"},
		{"-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-qm", "init"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, a...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
	return dir
}

func setup(t *testing.T) (*Project, *runner, *bytes.Buffer) {
	t.Helper()
	cfg := t.TempDir()
	t.Setenv("HDF_CONFIG_DIR", cfg)
	if err := os.MkdirAll(filepath.Join(cfg, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "bin", "hdf-linux-arm64"), []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"hdf", "hdf-tools"} {
		if err := os.MkdirAll(filepath.Join(cfg, "plugins", p, ".claude-plugin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cfg, "plugins", p, ".claude-plugin", "plugin.json"), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	adapters := filepath.Join(cfg, "adapters", "linux-arm64")
	if err := os.MkdirAll(adapters, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(adapters, "hdf-tracker-fake"), []byte("adapter"), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeTracker(t)
	r, out := &runner{}, &bytes.Buffer{}
	return &Project{R: r, Out: out, Arch: "arm64"}, r, out
}

// keyTracker is the token of the fake tracker's adapter.
const (
	keyTracker = "HDF_FAKE_TOKEN"
	keyForge   = "GH_TOKEN" // the token of the default forge, github
)

// fakeTracker answers describe for the adapter "fake" without running one.
func fakeTracker(t *testing.T) {
	t.Helper()
	saved := describeTracker
	describeTracker = func(s config.Setup) (tracker.Description, error) {
		if s.Tracker != "fake" {
			return tracker.Description{}, fmt.Errorf("no adapter for the tracker %q", s.Tracker)
		}
		return tracker.Description{Name: "Fake", TokenEnv: keyTracker, TokenHelp: "Token of the fake tracker.",
			Hosts: []string{s.TrackerConfig["host"]}}, nil
	}
	t.Cleanup(func() { describeTracker = saved })
}

// initUntilCheck runs init and accepts the end where only the readiness
// check fails: these tests are about what init sets up, not about the keys
// and profile a person adds later (setup_test.go covers those).
func initUntilCheck(ctx context.Context, g *Project, o InitOptions) error {
	err := g.Init(ctx, o)
	var nr *NotReady
	if errors.As(err, &nr) {
		return nil
	}
	return err
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestInitRefusesVisibleEnv(t *testing.T) {
	g, r, _ := setup(t)
	dir := agentProject(t, "site-a")
	err := g.Init(context.Background(), InitOptions{Dir: dir})
	if err == nil || !strings.Contains(err.Error(), "--move-env") {
		t.Fatalf("err = %v", err)
	}
	if len(r.docker) > 1 {
		t.Fatalf("nothing may run before the .env question is settled: %v", r.docker)
	}
}

func TestInitFullAndIdempotent(t *testing.T) {
	g, _, out := setup(t)
	ctx := context.Background()
	dir := agentProject(t, "site-a")
	if err := initUntilCheck(ctx, g, InitOptions{Dir: dir, MoveEnv: true}); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}

	// .env moved out, 0600, content intact, link in place.
	moved := filepath.Join(config.Dir(), "env", "site-a.env")
	if fi, err := os.Stat(moved); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("moved env: %v %v", fi, err)
	}
	if target, err := os.Readlink(filepath.Join(dir, ".env")); err != nil || target != moved {
		t.Fatalf(".env link: %q %v", target, err)
	}
	if read(t, filepath.Join(dir, ".env")) != "S3_SECRET=real-secret\n" {
		t.Fatal("the developer's stack must still read .env through the link")
	}

	// Branch.
	if b, _ := exec.Command("git", "-C", dir, "branch", "--show-current").Output(); strings.TrimSpace(string(b)) != "feature/hdf-agent" {
		t.Fatalf("branch %q", b)
	}

	// The agent's keys outside the repo, 0600.
	pdir := config.ProjectDir("site-a")
	agentEnv := filepath.Join(pdir, "agent.env")
	if st, err := os.Stat(agentEnv); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("agent.env: %v", err)
	}
	body := read(t, agentEnv)
	for _, k := range []string{"ANTHROPIC_API_KEY=\n", "GH_TOKEN=\n", "GIT_AUTHOR_NAME=HDF Agent\n", "GIT_COMMITTER_EMAIL=hdf-agent@localhost\n"} {
		if !strings.Contains(body, k) {
			t.Fatalf("agent.env lacks %q:\n%s", k, body)
		}
	}
	if strings.Contains(body, "real-secret") {
		t.Fatal("agent.env must not hold the developer's secrets")
	}

	// Generated files: the agent service, joined to the project's.
	dc := filepath.Join(dir, ".devcontainer")
	compose := read(t, filepath.Join(dc, "compose.yml"))
	for _, want := range []string{"name: hdf-site-a", "include:\n  - ../hdf/agent/compose.yml", "context: ../hdf/agent",
		"HDF_AGENT_BASE: ${HDF_AGENT_BASE:?run hdf project init}", `user: "0:0"`, `entrypoint: ["/usr/local/bin/hdf-entrypoint.sh"]`,
		"./base/hdf-entrypoint.sh:/usr/local/bin/hdf-entrypoint.sh:ro", `HDF_INTERNAL_HOSTS: "db"`, "db: { condition: service_started }", "hdf-keys: { condition: service_healthy }",
		`DATABASE_URL: "postgres://postgres:agent-only@db:5432/postgres"`, `APP_URL: "http://localhost:${HDF_APP_PORT}"`,
		"- cache:/home/agente/.cache/tool", "127.0.0.1:${HDF_APP_PORT:?run hdf project init}:8080",
		"${HDF_WORKSPACE:?start the agent with hdf agent up or hdf agent run}/.git/hooks:/workspace/.git/hooks:ro",
		"HDF_ENVIRONMENT_ID: ${HDF_ENVIRONMENT_ID:-}", "- hdf-keys-ca:/etc/hdf/keys:ro"} {
		if !strings.Contains(compose, want) {
			t.Fatalf("compose.yml lacks %q:\n%s", want, compose)
		}
	}
	// Only hdf-keys gets the keys.
	if strings.Count(compose, "HDF_AGENT_ENV") != 1 || strings.Index(compose, "HDF_AGENT_ENV") < strings.Index(compose, "\n  hdf-keys:\n") {
		t.Fatalf("the keys:\n%s", compose)
	}
	// The step without the firewall gets no key and no Claude files.
	_, prepare, _ := strings.Cut(compose, "\n  prepare:\n")
	prepare, _, _ = strings.Cut(prepare, "\n  hdf-keys:\n")
	if !strings.Contains(prepare, "cache:/home/agente/.cache/tool") || strings.Contains(prepare, "env_file") || strings.Contains(prepare, ".claude") {
		t.Fatalf("prepare service:\n%s", prepare)
	}
	if !strings.Contains(read(t, filepath.Join(dc, "base", "Dockerfile")), "gh auth git-credential") {
		t.Fatal("the base image has the forge's steps")
	}
	if st, _ := os.Stat(filepath.Join(dc, "base", "hdf-entrypoint.sh")); st.Mode().Perm() != 0o755 {
		t.Fatal("entrypoint must be executable")
	}
	local := read(t, filepath.Join(dc, ".env"))
	for _, want := range []string{"HDF_APP_PORT=", "HDF_AGENT_BASE=hdf-agent-base:github-", "HDF_AGENT_ENV=" + agentEnv, "HDF_BIN=" + filepath.Join(config.Dir(), "bin", "hdf-linux-arm64"),
		"HDF_PLUGINS=" + filepath.Join(config.Dir(), "plugins"), "HDF_ADAPTERS=" + filepath.Join(config.Dir(), "adapters", "linux-arm64")} {
		if !strings.Contains(local, want) {
			t.Fatalf(".devcontainer/.env lacks %q:\n%s", want, local)
		}
	}
	for _, p := range []string{".devcontainer/.env", ".hdf/screenshots/a.png"} {
		if err := exec.Command("git", "-C", dir, "check-ignore", "-q", p).Run(); err != nil {
			t.Fatalf("git must ignore %s:\n%s", p, read(t, filepath.Join(dir, ".gitignore")))
		}
	}

	// Second run: same keys and port, nothing rewritten.
	agent1, local1 := read(t, agentEnv), local
	out.Reset()
	if err := initUntilCheck(ctx, g, InitOptions{Dir: dir}); err != nil {
		t.Fatalf("second init: %v\n%s", err, out)
	}
	if read(t, agentEnv) != agent1 || read(t, filepath.Join(dc, ".env")) != local1 {
		t.Fatal("a second init must keep keys and port")
	}
	if strings.Contains(out.String(), "created") || strings.Contains(out.String(), "replaced") {
		t.Fatalf("second init rewrote files:\n%s", out)
	}

	// A person's key is kept on re-run.
	if err := os.WriteFile(agentEnv, []byte(strings.Replace(agent1, "GH_TOKEN=\n", "GH_TOKEN=ghs_filled\n", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	// A generated file is hdf's: init writes it again.
	if err := os.WriteFile(filepath.Join(dc, "compose.yml"), []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := initUntilCheck(ctx, g, InitOptions{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(dc, "compose.yml")) != compose || !strings.Contains(out.String(), "replaced   .devcontainer/compose.yml") {
		t.Fatalf("init must write the generated file again:\n%s", out)
	}
	if !strings.Contains(read(t, agentEnv), "GH_TOKEN=ghs_filled") {
		t.Fatal("init must keep keys a person filled")
	}
}

func TestPortsDifferPerProject(t *testing.T) {
	g, _, out := setup(t)
	ctx := context.Background()
	a, b := agentProject(t, "site-a"), agentProject(t, "site-b")
	for _, d := range []string{a, b} {
		if err := initUntilCheck(ctx, g, InitOptions{Dir: d, MoveEnv: true}); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	pa := read(t, filepath.Join(a, ".devcontainer", ".env"))
	pb := read(t, filepath.Join(b, ".devcontainer", ".env"))
	if envLine(pa, "HDF_APP_PORT") == envLine(pb, "HDF_APP_PORT") {
		t.Fatalf("two projects share a port:\n%s\n%s", pa, pb)
	}
	if err := g.Init(ctx, InitOptions{Dir: b, AppPort: mustPort(t, pa, "HDF_APP_PORT")}); err == nil {
		t.Fatal("a port of another project must be refused")
	}
}

func envLine(s, k string) string {
	for _, l := range strings.Split(s, "\n") {
		if strings.HasPrefix(l, k+"=") {
			return l
		}
	}
	return ""
}

func mustPort(t *testing.T, env, key string) int {
	t.Helper()
	for _, l := range strings.Split(env, "\n") {
		if v, ok := strings.CutPrefix(l, key+"="); ok {
			var n int
			for _, c := range v {
				n = n*10 + int(c-'0')
			}
			return n
		}
	}
	t.Fatalf("no %s", key)
	return 0
}

func TestInitRejectsLinkInsideProject(t *testing.T) {
	g, _, _ := setup(t)
	dir := agentProject(t, "site-a")
	if err := os.Rename(filepath.Join(dir, ".env"), filepath.Join(dir, "secrets.env")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("secrets.env", filepath.Join(dir, ".env")); err != nil {
		t.Fatal(err)
	}
	if err := g.Init(context.Background(), InitOptions{Dir: dir}); err == nil || !strings.Contains(err.Error(), "inside the project") {
		t.Fatalf("err = %v", err)
	}
}

func TestInitNeedsTheProjectsDockerfile(t *testing.T) {
	g, _, _ := setup(t)
	dir := agentProject(t, "site-a")
	if err := os.Remove(filepath.Join(dir, agentDockerfile)); err != nil {
		t.Fatal(err)
	}
	if err := g.Init(context.Background(), InitOptions{Dir: dir, MoveEnv: true}); err == nil || !strings.Contains(err.Error(), "hdf/agent/Dockerfile is missing") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Readlink(filepath.Join(dir, ".env")); err == nil {
		t.Fatal(".env must not move when init stops on the agent files")
	}
}

func TestSeedAndRemove(t *testing.T) {
	g, r, out := setup(t)
	ctx := context.Background()
	dir := agentProject(t, "site-a")
	if err := initUntilCheck(ctx, g, InitOptions{Dir: dir, MoveEnv: true}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := g.Seed(ctx, SeedOptions{Dir: dir, Args: []string{"--small"}}); err != nil {
		t.Fatalf("seed: %v\n%s", err, out)
	}
	if !strings.Contains(out.String(), "seed site-a compose.yml docker --small") {
		t.Fatalf("seed output:\n%s", out)
	}
	if err := g.Remove(ctx, RemoveOptions{Dir: dir}); err != nil {
		t.Fatalf("remove: %v\n%s", err, out)
	}
	if last := strings.Join(r.docker[len(r.docker)-1], " "); last != "compose -p hdf-site-a down --remove-orphans" {
		t.Fatalf("remove keeps the volumes without --drop-data: %v", last)
	}
	if err := initUntilCheck(ctx, g, InitOptions{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	if err := g.Remove(ctx, RemoveOptions{Dir: dir, DropData: true, RestoreEnv: true}); err != nil {
		t.Fatal(err)
	}
	if last := strings.Join(r.docker[len(r.docker)-1], " "); last != "volume rm --force hdf-site-a_claude" || strings.Join(r.docker[len(r.docker)-2], " ") != "compose -p hdf-site-a down --remove-orphans --volumes" {
		t.Fatalf("docker calls: %v", r.docker)
	}
	if _, err := os.Stat(config.ProjectDir("site-a")); !os.IsNotExist(err) {
		t.Fatal("project config must be gone")
	}
	if st, err := os.Lstat(filepath.Join(dir, ".env")); err != nil || st.Mode()&os.ModeSymlink != 0 || read(t, filepath.Join(dir, ".env")) != "S3_SECRET=real-secret\n" {
		t.Fatal(".env must be back as a regular file with its content")
	}
	if err := g.Remove(ctx, RemoveOptions{Dir: dir}); err == nil {
		t.Fatal("removing twice must say it is not set up")
	}
}

func TestInitNeedsPlugins(t *testing.T) {
	g, _, _ := setup(t)
	dir := agentProject(t, "site-a")
	if err := os.RemoveAll(filepath.Join(config.Dir(), "plugins", "hdf")); err != nil {
		t.Fatal(err)
	}
	err := g.Init(context.Background(), InitOptions{Dir: dir, MoveEnv: true})
	if err == nil || !strings.Contains(err.Error(), "install hdf again") {
		t.Fatalf("init without plugins: %v", err)
	}
	if fi, err := os.Lstat(filepath.Join(dir, ".env")); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal(".env must stay in place when init stops on a missing prerequisite")
	}
}
