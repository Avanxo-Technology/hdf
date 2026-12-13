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
	"github.com/Avanxo-Technology/hdf/cli/internal/infra"
	"github.com/Avanxo-Technology/hdf/cli/internal/sys"
	"github.com/Avanxo-Technology/hdf/cli/tracker"
)

type fakeInfra struct {
	ups          int
	provisioned  []infra.Project
	deprovisions []infra.Project
	dropped      bool
	seeded       string
}

func (f *fakeInfra) Up(context.Context) error { f.ups++; return nil }
func (f *fakeInfra) Provision(_ context.Context, p infra.Project) error {
	f.provisioned = append(f.provisioned, p)
	return nil
}
func (f *fakeInfra) Deprovision(_ context.Context, p infra.Project, drop bool) error {
	f.deprovisions = append(f.deprovisions, p)
	f.dropped = drop
	return nil
}
func (f *fakeInfra) Seed(_ context.Context, _ infra.Project, data string) (int, error) {
	f.seeded = data
	return 1, nil
}
func (f *fakeInfra) Export(context.Context, string, string) (string, error) { return "", nil }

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

func gositeProject(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	files := map[string]string{
		"docker-compose.yml":        "services: {}\n",
		"go.mod":                    "module example.com/x\n\ngo 1.25\n",
		"cockpit/config.php":        "<?php\n",
		"deploy/Dockerfile.cms":     "FROM scratch\n",
		"deploy/Dockerfile.dev":     "# dev\nFROM golang:1.26.10-alpine\n",
		"internal/config/config.go": "package config\n\nconst Project = \"" + name + "\"\n",
		".gitignore":                ".env\n",
		".env":                      "S3_SECRET=real-secret\n",
	}
	for f, c := range files {
		p := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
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

func setup(t *testing.T) (*Gosite, *fakeInfra, *runner, *bytes.Buffer) {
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
	fi, r, out := &fakeInfra{}, &runner{}, &bytes.Buffer{}
	return &Gosite{R: r, Infra: fi, Names: infra.DefaultNames, Out: out, Home: t.TempDir(), Arch: "arm64"}, fi, r, out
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
func initUntilCheck(ctx context.Context, g *Gosite, o InitOptions) error {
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
	g, fi, _, _ := setup(t)
	dir := gositeProject(t, "site-a")
	err := g.Init(context.Background(), InitOptions{Dir: dir})
	if err == nil || !strings.Contains(err.Error(), "--move-env") {
		t.Fatalf("err = %v", err)
	}
	if fi.ups != 0 {
		t.Fatal("nothing may happen before the .env question is settled")
	}
}

func TestInitFullAndIdempotent(t *testing.T) {
	g, fi, _, out := setup(t)
	ctx := context.Background()
	dir := gositeProject(t, "site-a")
	if err := initUntilCheck(ctx, g, InitOptions{Dir: dir, MoveEnv: true}); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}

	// .env moved out, 0600, content intact, link in place.
	moved := filepath.Join(g.Home, ".config", "gosite", "site-a.env")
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

	// Provisioned with the prefix of gosite's const Project.
	if len(fi.provisioned) != 1 || fi.provisioned[0].KeyPrefix != "site-a:" || fi.provisioned[0].DB != "site-a" {
		t.Fatalf("provisioned: %+v", fi.provisioned)
	}

	// Credentials outside the repo, 0600, with the keys the stack needs.
	pdir := config.ProjectDir("site-a")
	for f, keys := range map[string][]string{
		"stack.env": {"MONGO_HOST=hdf-agent-mongo", "MONGO_DB=site-a", "MONGO_USER=site-a-agent", "MONGO_PASSWORD=", "COCKPIT_SEC_KEY=", "COCKPIT_API_TOKEN="},
		"agent.env": {"APP_ENV=development", "REDIS_URL=redis://site-a-agent:", "@hdf-agent-redis:6379/0", "SITE_URL=http://localhost:", "ANTHROPIC_API_KEY=\n", "GH_TOKEN=\n", "GIT_AUTHOR_NAME=HDF Agent\n", "GIT_COMMITTER_EMAIL=hdf-agent@localhost\n"},
	} {
		p := filepath.Join(pdir, f)
		if st, err := os.Stat(p); err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v", f, err)
		}
		body := read(t, p)
		for _, k := range keys {
			if !strings.Contains(body, k) {
				t.Fatalf("%s lacks %q:\n%s", f, k, body)
			}
		}
		if strings.Contains(body, "real-secret") {
			t.Fatalf("%s must not hold the developer's secrets", f)
		}
	}

	// Rendered files.
	dc := filepath.Join(dir, ".devcontainer")
	if !strings.Contains(read(t, filepath.Join(dc, "Dockerfile")), "ARG GO_VERSION=1.26.10") {
		t.Fatal("Go version must follow deploy/Dockerfile.dev")
	}
	compose := read(t, filepath.Join(dc, "compose.yml"))
	for _, want := range []string{"name: hdf-site-a", `HDF_INTERNAL_HOSTS: "hdf-agent-mongo hdf-agent-redis cms"`, "name: hdf-agents", "${HDF_WORKSPACE:?run hdf project init}/.git/hooks:/workspace/.git/hooks:ro", "127.0.0.1:${HDF_APP_PORT", "../.hdf:/workspace/.hdf"} {
		if !strings.Contains(compose, want) {
			t.Fatalf("compose.yml lacks %q", want)
		}
	}
	if st, _ := os.Stat(filepath.Join(dc, "hdf-entrypoint.sh")); st.Mode().Perm() != 0o755 {
		t.Fatal("entrypoint must be executable")
	}
	local := read(t, filepath.Join(dc, ".env"))
	for _, want := range []string{"HDF_APP_PORT=", "HDF_CMS_PORT=", "HDF_STACK_ENV=" + pdir, "HDF_BIN=" + filepath.Join(config.Dir(), "bin", "hdf-linux-arm64"), "HDF_PLUGINS=" + filepath.Join(config.Dir(), "plugins"), "HDF_WORKSPACE=" + dir,
		"HDF_ADAPTERS=" + filepath.Join(config.Dir(), "adapters", "linux-arm64")} {
		if !strings.Contains(local, want) {
			t.Fatalf(".devcontainer/.env lacks %q:\n%s", want, local)
		}
	}
	for _, p := range []string{".devcontainer/.env", ".hdf/screenshots/a.png"} {
		if err := exec.Command("git", "-C", dir, "check-ignore", "-q", p).Run(); err != nil {
			t.Fatalf("git must ignore %s:\n%s", p, read(t, filepath.Join(dir, ".gitignore")))
		}
	}

	// Second run: same credentials and ports, nothing rewritten.
	stack1, agent1 := read(t, filepath.Join(pdir, "stack.env")), read(t, filepath.Join(pdir, "agent.env"))
	out.Reset()
	if err := initUntilCheck(ctx, g, InitOptions{Dir: dir}); err != nil {
		t.Fatalf("second init: %v\n%s", err, out)
	}
	if read(t, filepath.Join(pdir, "stack.env")) != stack1 || read(t, filepath.Join(pdir, "agent.env")) != agent1 {
		t.Fatal("a second init must keep credentials and ports")
	}
	if strings.Contains(out.String(), "created") || strings.Contains(out.String(), "replaced") {
		t.Fatalf("second init rewrote files:\n%s", out)
	}
	if len(fi.provisioned) != 2 || fi.provisioned[1] != fi.provisioned[0] {
		t.Fatal("re-provision must use the same users and passwords")
	}

	// A person's credential is kept on re-run.
	agentPath := filepath.Join(pdir, "agent.env")
	if err := os.WriteFile(agentPath, []byte(strings.Replace(agent1, "GH_TOKEN=\n", "GH_TOKEN=ghs_filled\n", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	// A local edit of a generated file is kept unless --force.
	if err := os.WriteFile(filepath.Join(dc, "compose.yml"), []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := initUntilCheck(ctx, g, InitOptions{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(dc, "compose.yml")) != "edited\n" || !strings.Contains(out.String(), "kept") {
		t.Fatal("an edited file must be kept without --force")
	}
	if !strings.Contains(read(t, agentPath), "GH_TOKEN=ghs_filled") {
		t.Fatal("init must keep credentials a person filled")
	}
	if err := initUntilCheck(ctx, g, InitOptions{Dir: dir, Force: true}); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(dc, "compose.yml")) == "edited\n" {
		t.Fatal("--force must replace the file")
	}
}

func TestPortsDifferPerProject(t *testing.T) {
	g, _, _, out := setup(t)
	ctx := context.Background()
	a, b := gositeProject(t, "site-a"), gositeProject(t, "site-b")
	for _, d := range []string{a, b} {
		if err := initUntilCheck(ctx, g, InitOptions{Dir: d, MoveEnv: true}); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	pa := read(t, filepath.Join(a, ".devcontainer", ".env"))
	pb := read(t, filepath.Join(b, ".devcontainer", ".env"))
	port := func(s, k string) string {
		for _, l := range strings.Split(s, "\n") {
			if strings.HasPrefix(l, k+"=") {
				return l
			}
		}
		return ""
	}
	if port(pa, "HDF_APP_PORT") == port(pb, "HDF_APP_PORT") || port(pa, "HDF_CMS_PORT") == port(pb, "HDF_CMS_PORT") {
		t.Fatalf("two projects share ports:\n%s\n%s", pa, pb)
	}
	if err := g.Init(ctx, InitOptions{Dir: b, AppPort: mustPort(t, pa, "HDF_APP_PORT"), CMSPort: 9001}); err == nil {
		t.Fatal("a port of another project must be refused")
	}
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
	g, _, _, _ := setup(t)
	dir := gositeProject(t, "site-a")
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

func TestNotAGositeProject(t *testing.T) {
	g, _, _, _ := setup(t)
	if err := g.Init(context.Background(), InitOptions{Dir: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "gosite project") {
		t.Fatalf("err = %v", err)
	}
}

func TestSeedAndRemove(t *testing.T) {
	g, fi, r, out := setup(t)
	ctx := context.Background()
	dir := gositeProject(t, "site-a")
	if err := initUntilCheck(ctx, g, InitOptions{Dir: dir, MoveEnv: true}); err != nil {
		t.Fatal(err)
	}
	seed := filepath.Join(t.TempDir(), "seed.ndjson")
	if err := os.WriteFile(seed, []byte(`{"c":"pages","d":{"_id":1}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := g.Seed(ctx, SeedOptions{Dir: dir, File: seed}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fi.seeded, `"pages"`) {
		t.Fatalf("seeded %q", fi.seeded)
	}
	if err := g.Remove(ctx, RemoveOptions{Dir: dir, DropData: true, RestoreEnv: true}); err != nil {
		t.Fatalf("remove: %v\n%s", err, out)
	}
	if len(fi.deprovisions) != 1 || !fi.dropped || fi.deprovisions[0].MongoUser != "site-a-agent" {
		t.Fatalf("deprovision: %+v drop=%v", fi.deprovisions, fi.dropped)
	}
	last := r.docker[len(r.docker)-1]
	if strings.Join(last, " ") != "compose -p hdf-site-a down --volumes --remove-orphans" {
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
	g, fi, _, _ := setup(t)
	dir := gositeProject(t, "site-a")
	if err := os.RemoveAll(filepath.Join(config.Dir(), "plugins", "hdf")); err != nil {
		t.Fatal(err)
	}
	err := g.Init(context.Background(), InitOptions{Dir: dir, MoveEnv: true})
	if err == nil || !strings.Contains(err.Error(), "make install") {
		t.Fatalf("init without plugins: %v", err)
	}
	if fi.ups != 0 {
		t.Fatal("the infrastructure must not start when the plugins are missing")
	}
	if _, err := os.Lstat(filepath.Join(dir, ".env")); err != nil {
		t.Fatal(".env must stay in place when init stops on a missing prerequisite")
	}
	if fi, err := os.Lstat(filepath.Join(dir, ".env")); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal(".env must not be moved when init stops on a missing prerequisite")
	}
}
