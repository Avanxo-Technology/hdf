package pack

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
)

const orgProfile = `meta: { level: org }
repository:
  branches:
    work: REQUIRED
    qa: REQUIRED
    prod: main
  agent_author: { email: agent@example.test }
workflow:
  tracker_adapter: fake
  tracker_host: tracker.example.test
isolation:
  host_role: specialist
  agent_workspace: own_clone
  limits: { memory: 4g, cpus: 2, processes: 512, max_minutes: 120 }
`

const projectProfile = `meta: { level: project }
repository:
  branches:
    work: ["feature/*", "fix/*"]
    qa: development
`

// profiledProject is a project with HDF profiles, an origin remote and
// local Claude settings of the developer.
func profiledProject(t *testing.T, org, proj string) string {
	t.Helper()
	dir := agentProject(t, "site-a")
	for f, c := range map[string]string{
		"hdf/org-profile.yml":         org,
		"hdf/profile.yml":             proj,
		".claude/settings.local.json": `{"permissions": {"allow": ["Bash(ls)"]}}`,
	} {
		p := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("git", "-C", dir, "remote", "add", "origin", "git@github.com:example/site-a.git").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	return dir
}

func notReady(t *testing.T, err error) []string {
	t.Helper()
	var nr *NotReady
	if !errors.As(err, &nr) {
		t.Fatalf("want NotReady, got %v", err)
	}
	return nr.Problems
}

// fillKeys fills the agent's keys for the auth the tests' profiles use.
func fillKeys(t *testing.T) {
	t.Helper()
	setKeys(t, "site-a", map[string]string{keyAPI: "filled", keyForge: "filled", keyTracker: "filled"})
}

func setKeys(t *testing.T, name string, keys map[string]string) {
	t.Helper()
	path := filepath.Join(config.ProjectDir(name), "agent.env")
	env, err := config.ReadEnv(path)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range keys {
		env.Set(k, v)
	}
	if err := env.Write(path); err != nil {
		t.Fatal(err)
	}
}

func TestInitStopsUntilReadyThenPasses(t *testing.T) {
	g, _, out := setup(t)
	ctx := context.Background()
	dir := profiledProject(t, orgProfile, projectProfile)

	problems := notReady(t, g.Init(ctx, InitOptions{Dir: dir, MoveEnv: true}))
	if len(problems) != 1 || !strings.Contains(problems[0], "ANTHROPIC_API_KEY, GH_TOKEN, HDF_FAKE_TOKEN") {
		t.Fatalf("only the agent's keys must be missing: %q", problems)
	}
	if strings.Contains(out.String(), "Agent environment ready") {
		t.Fatal("init must not say ready while the check fails")
	}

	// A clone for one environment, pointed at the developer's remote.
	ws := filepath.Join(t.TempDir(), "environment", "workspace")
	if err := CloneWorkspace(ctx, g.R, dir, ws); err != nil {
		t.Fatal(err)
	}
	if url, err := exec.Command("git", "-C", ws, "remote", "get-url", "origin").Output(); err != nil || strings.TrimSpace(string(url)) != "git@github.com:example/site-a.git" {
		t.Fatalf("clone origin %q %v", url, err)
	}
	if left, err := exec.Command("git", "-C", ws, "log", "--oneline", "--branches", "--not", "--remotes").Output(); err != nil || len(left) > 0 {
		t.Fatalf("the developer's commits are not the agent's work: %q %v", left, err)
	}

	// The host's sessions run as the specialist; other local settings stay.
	settings := read(t, filepath.Join(dir, hostSettings))
	if !strings.Contains(settings, `"HDF_AGENT_ROLE": "specialist"`) || !strings.Contains(settings, `"Bash(ls)"`) {
		t.Fatalf("settings:\n%s", settings)
	}
	if err := exec.Command("git", "-C", dir, "check-ignore", "-q", hostSettings).Run(); err != nil {
		t.Fatal("git must ignore the host's local settings")
	}

	fillKeys(t)
	if err := Check(dir); err != nil {
		t.Fatalf("check after the keys: %v", err)
	}
	out.Reset()
	if err := g.Init(ctx, InitOptions{Dir: dir}); err != nil {
		t.Fatalf("second init: %v\n%s", err, out)
	}
	if !strings.Contains(out.String(), "Agent environment ready") {
		t.Fatalf("second init must end ready:\n%s", out)
	}
}

func TestCheckReportsWhatIsMissing(t *testing.T) {
	g, _, _ := setup(t)
	ctx := context.Background()
	dir := profiledProject(t, orgProfile, "meta: { level: project }\n")
	if err := initUntilCheck(ctx, g, InitOptions{Dir: dir, MoveEnv: true}); err != nil {
		t.Fatal(err)
	}
	fillKeys(t)

	// Branches left REQUIRED by the organization and not set by the project.
	problems := notReady(t, Check(dir))
	if len(problems) != 2 || !strings.Contains(problems[0], "repository.branches.work") || !strings.Contains(problems[1], "repository.branches.qa") {
		t.Fatalf("problems %q", problems)
	}

	// A forge other than GitHub: the agent's keys and tools are GitHub's.
	if err := os.WriteFile(filepath.Join(dir, "hdf", "profile.yml"), []byte("meta: { level: project }\nrepository: { forge: gitlab }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if problems := notReady(t, Check(dir)); !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, "repository.forge is gitlab: hdf supports github") }) {
		t.Fatalf("problems %q", problems)
	}
	if err := os.WriteFile(filepath.Join(dir, "hdf", "profile.yml"), []byte("meta: { level: project }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// A generated file that differs, and a host session without its role.
	if err := os.WriteFile(filepath.Join(dir, "hdf", "profile.yml"), []byte(projectProfile), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".devcontainer", "compose.yml"), []byte("volumes: [..:/workspace]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := setHostRole(dir, ""); err != nil {
		t.Fatal(err)
	}
	problems = notReady(t, Check(dir))
	if len(problems) != 2 || !strings.Contains(problems[0], ".devcontainer/compose.yml differ") || !strings.Contains(problems[1], "rule 19") {
		t.Fatalf("problems %q", problems)
	}
}

func TestCheckFollowsTheTrackerAdapter(t *testing.T) {
	g, _, out := setup(t)
	dir := profiledProject(t, orgProfile, projectProfile)
	if err := g.Init(context.Background(), InitOptions{Dir: dir, MoveEnv: true}); err == nil {
		t.Fatal("init without keys must stop")
	}
	fillKeys(t)
	if err := Check(dir); err != nil {
		t.Fatalf("check: %v\n%s", err, out)
	}
	local := read(t, filepath.Join(dir, ".devcontainer", ".env"))
	agent := read(t, filepath.Join(config.ProjectDir("site-a"), "agent.env"))
	if !strings.Contains(local, "HDF_TRACKER_HOSTS=tracker.example.test\n") || !strings.Contains(agent, "GIT_AUTHOR_EMAIL=agent@example.test\n") {
		t.Fatalf(".env:\n%s\nagent.env:\n%s", local, agent)
	}
	// The forge's hosts, tool and image tag come from repository.forge.
	if !strings.Contains(local, "HDF_FORGE_HOSTS="+forgeHosts(forges["github"])+"\n") {
		t.Fatalf(".env:\n%s", local)
	}
	dockerfile := read(t, filepath.Join(dir, ".devcontainer", "base", "Dockerfile"))
	if !strings.Contains(dockerfile, "repository.forge: github") || !strings.Contains(dockerfile, "gh auth git-credential") || !strings.Contains(local, "HDF_AGENT_BASE=hdf-agent-base:github-") {
		t.Fatalf("Dockerfile:\n%s\n.env:\n%s", dockerfile, local)
	}

	// A .env written for other forge hosts: the firewall is stale.
	stale := strings.Replace(local, "HDF_FORGE_HOSTS=github.com", "HDF_FORGE_HOSTS=gitlab.com", 1)
	if err := os.WriteFile(filepath.Join(dir, ".devcontainer", ".env"), []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}
	if p := notReady(t, Check(dir)); len(p) != 1 || !strings.Contains(p[0], "forge hosts") {
		t.Fatalf("problems %q", p)
	}
	if err := os.WriteFile(filepath.Join(dir, ".devcontainer", ".env"), []byte(local), 0o644); err != nil {
		t.Fatal(err)
	}

	// The profile moves the tracker to another host: the firewall is stale.
	org := strings.Replace(orgProfile, "tracker.example.test", "tracker2.example.test", 1)
	if err := os.WriteFile(filepath.Join(dir, "hdf", "org-profile.yml"), []byte(org), 0o644); err != nil {
		t.Fatal(err)
	}
	if p := notReady(t, Check(dir)); len(p) != 1 || !strings.Contains(p[0], "tracker2.example.test") {
		t.Fatalf("problems %q", p)
	}

	// An adapter the machine does not have.
	org = strings.Replace(orgProfile, "tracker_adapter: fake", "tracker_adapter: other", 1)
	if err := os.WriteFile(filepath.Join(dir, "hdf", "org-profile.yml"), []byte(org), 0o644); err != nil {
		t.Fatal(err)
	}
	if p := notReady(t, Check(dir)); !strings.Contains(strings.Join(p, "\n"), `no adapter for the tracker "other"`) {
		t.Fatalf("problems %q", p)
	}
}

func TestCheckFollowsTheQAOrigin(t *testing.T) {
	g, _, _ := setup(t)
	dir := profiledProject(t, orgProfile, projectProfile+"environments: { qa: { url: https://qa.example.test/ } }\n")
	if err := initUntilCheck(context.Background(), g, InitOptions{Dir: dir, MoveEnv: true}); err != nil {
		t.Fatal(err)
	}
	fillKeys(t)
	env := filepath.Join(dir, ".devcontainer", ".env")
	local := read(t, env)
	if !strings.Contains(local, "HDF_QA_ORIGIN=https://qa.example.test\n") {
		t.Fatalf(".env:\n%s", local)
	}

	// A .env from before the profile named this site. It matters only to a
	// project that has the QA password.
	stale := strings.Replace(local, "https://qa.example.test", "https://old.example.test", 1)
	if err := os.WriteFile(env, []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Check(dir); err != nil {
		t.Fatalf("without the password: %v", err)
	}
	setKeys(t, "site-a", map[string]string{keyQA: "user:hunter2"})
	if p := notReady(t, Check(dir)); len(p) != 1 || !strings.Contains(p[0], "https://qa.example.test") || strings.Contains(p[0], "hunter2") {
		t.Fatalf("problems %q", p)
	}
}

func TestHostRoleNeedsOwnClone(t *testing.T) {
	g, _, _ := setup(t)
	org := strings.Replace(orgProfile, "agent_workspace: own_clone", "agent_workspace: checkout", 1)
	dir := profiledProject(t, org, projectProfile)
	problems := notReady(t, g.Init(context.Background(), InitOptions{Dir: dir, MoveEnv: true}))
	if !strings.Contains(strings.Join(problems, "\n"), "needs isolation.agent_workspace: own_clone") {
		t.Fatalf("problems %q", problems)
	}
	if role, _ := hostRole(dir); role != "" {
		t.Fatal("the host role must not be written where the container reads the same settings")
	}
}

func TestRemoveKeepsUnpushedAgentWork(t *testing.T) {
	g, _, _ := setup(t)
	ctx := context.Background()
	dir := profiledProject(t, orgProfile, projectProfile)
	if err := initUntilCheck(ctx, g, InitOptions{Dir: dir, MoveEnv: true}); err != nil {
		t.Fatal(err)
	}
	// The clone that earlier versions of hdf kept for the project.
	ws := workspaceDir("site-a")
	if err := CloneWorkspace(ctx, g.R, dir, ws); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "work.txt"), []byte("agent work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := g.Remove(ctx, RemoveOptions{Dir: dir})
	if err == nil || !strings.Contains(err.Error(), "--drop-work") {
		t.Fatalf("remove with unsaved work: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws, "work.txt")); err != nil {
		t.Fatal("the agent's work must stay")
	}
	if err := g.Remove(ctx, RemoveOptions{Dir: dir, DropWork: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ws); !os.IsNotExist(err) {
		t.Fatal("--drop-work removes the clone")
	}
	settings := read(t, filepath.Join(dir, hostSettings))
	if strings.Contains(settings, "HDF_AGENT_ROLE") || !strings.Contains(settings, `"Bash(ls)"`) {
		t.Fatalf("remove takes back only the host role:\n%s", settings)
	}
}

func TestCheckNeedsLimits(t *testing.T) {
	g, _, _ := setup(t)
	org := strings.Replace(orgProfile, "memory: 4g, ", "", 1)
	dir := profiledProject(t, org, projectProfile)
	problems := strings.Join(notReady(t, g.Init(context.Background(), InitOptions{Dir: dir, MoveEnv: true})), "\n")
	if !strings.Contains(problems, "set isolation.limits (memory);") {
		t.Fatalf("problems %q", problems)
	}
}

func TestInitRemovesItsOldDevcontainer(t *testing.T) {
	g, _, _ := setup(t)
	dir := profiledProject(t, orgProfile, projectProfile)
	path := filepath.Join(dir, ".devcontainer", "devcontainer.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	for text, stays := range map[string]bool{"{\"name\": \"the project's own\"}": true, "{\n  \"initializeCommand\": \"hdf agent base --dir .\"\n}": false} {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := initUntilCheck(context.Background(), g, InitOptions{Dir: dir, MoveEnv: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); (err == nil) != stays {
			t.Fatalf("%s: stays %v, %v", text, stays, err)
		}
	}
}

func TestAgentSpecRefusesSharedVolumes(t *testing.T) {
	for _, text := range []string{"volumes: {data: {name: shared}}\n", "volumes: {data: {external: true}}\n", "networks: {default: {name: shared}}\n", "include: [other.yml]\n"} {
		dir := agentProject(t, "site-a")
		path := filepath.Join(dir, "hdf", "agent", "compose.yml")
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadAgentSpec(dir); err == nil || !strings.Contains(err.Error(), "shared between environments") && !strings.Contains(err.Error(), "include is not supported") {
			t.Fatalf("%s: %v", text, err)
		}
	}
}
