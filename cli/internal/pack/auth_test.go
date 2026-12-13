package pack

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
)

// answers replays a person's answers at the terminal, in order.
func answers(t *testing.T, a ...string) func(string, bool) (string, error) {
	t.Helper()
	return func(prompt string, _ bool) (string, error) {
		if len(a) == 0 {
			return "", fmt.Errorf("unexpected question %q", prompt)
		}
		next := a[0]
		a = a[1:]
		return next, nil
	}
}

func noLogin(t *testing.T, logged bool) {
	t.Helper()
	old := claudeLogin
	claudeLogin = func(string, string) bool { return logged }
	t.Cleanup(func() { claudeLogin = old })
}

const sessionOrg = orgProfile + "  agent_auth: session\n"

func TestInitRecordsAgentAuthAndChecksSession(t *testing.T) {
	g, _, _, out := setup(t)
	noLogin(t, false)
	ctx := context.Background()
	dir := profiledProject(t, sessionOrg, projectProfile)

	// The person accepts the organization's value; no keys at hand yet.
	g.Ask = answers(t, "", "", "", "")
	problems := notReady(t, g.Init(ctx, InitOptions{Dir: dir, MoveEnv: true}))
	if !strings.Contains(read(t, filepath.Join(dir, "hdf", "profile.yml")), "agent_auth: session") {
		t.Fatal("init must record the choice in the project profile")
	}
	all := strings.Join(problems, "\n")
	if !strings.Contains(all, "GH_TOKEN, HDF_FAKE_TOKEN missing") || !strings.Contains(all, "no Claude login") || strings.Contains(all, keyAPI) {
		t.Fatalf("problems %q", problems)
	}
	if !strings.Contains(out.String(), "claude setup-token") {
		t.Fatalf("init must say where the Claude token comes from:\n%s", out)
	}
	env := read(t, filepath.Join(config.ProjectDir("site-a"), "agent.env"))
	if strings.Contains(env, keyAPI) || !strings.Contains(env, keyOAuth+"=") {
		t.Fatalf("agent.env for session:\n%s", env)
	}

	// A login inside the container is enough without a token.
	setKeys(t, "site-a", map[string]string{keyGitHub: "gh", keyTracker: "pl"})
	noLogin(t, true)
	if err := Check(dir); err != nil {
		t.Fatalf("login in the volume: %v", err)
	}
	// An Anthropic key would win over the subscription: the check fails.
	setKeys(t, "site-a", map[string]string{keyAPI: "sk-ant"})
	if p := notReady(t, Check(dir)); len(p) != 1 || !strings.Contains(p[0], "remove ANTHROPIC_API_KEY") {
		t.Fatalf("problems %q", p)
	}

	// hdf project keys offers to remove it and takes a token.
	noLogin(t, false)
	g.Ask = answers(t, "", "", "oauth-token", "y")
	out.Reset()
	if err := g.Keys(KeysOptions{Dir: dir, All: true}); err != nil {
		t.Fatalf("keys: %v\n%s", err, out)
	}
	env = read(t, filepath.Join(config.ProjectDir("site-a"), "agent.env"))
	if !strings.Contains(env, keyOAuth+"=oauth-token\n") || !strings.Contains(env, keyAPI+"=\n") || !strings.Contains(env, keyGitHub+"=gh\n") {
		t.Fatalf("agent.env:\n%s", env)
	}
	if strings.Contains(out.String(), "oauth-token") {
		t.Fatal("a key must never be printed")
	}
}

func TestInitAgentAuthFlag(t *testing.T) {
	g, _, _, _ := setup(t)
	ctx := context.Background()
	dir := profiledProject(t, sessionOrg, projectProfile)
	if err := initUntilCheck(ctx, g, InitOptions{Dir: dir, MoveEnv: true, AgentAuth: config.AuthAPIKey}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, filepath.Join(dir, "hdf", "profile.yml")), "agent_auth: api_key") {
		t.Fatal("the flag decides when the project has no value")
	}
	if err := g.Init(ctx, InitOptions{Dir: dir, AgentAuth: config.AuthSession}); err == nil || !strings.Contains(err.Error(), "change it there") {
		t.Fatalf("a flag against the project's value: %v", err)
	}
}

func TestInitNameFromProfileAndRename(t *testing.T) {
	g, _, _, out := setup(t)
	ctx := context.Background()
	dir := profiledProject(t, orgProfile, projectProfile)
	if err := initUntilCheck(ctx, g, InitOptions{Dir: dir, MoveEnv: true}); err != nil {
		t.Fatal(err)
	}
	setKeys(t, "site-a", map[string]string{keyAPI: "k", keyGitHub: "gh", keyTracker: "pl"})

	// The profile now names the project otherwise: init stops before changing anything.
	if err := os.WriteFile(filepath.Join(dir, "hdf", "profile.yml"), []byte(strings.Replace(projectProfile, "level: project", "level: project, name: site-b", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	err := g.Init(ctx, InitOptions{Dir: dir})
	if err == nil || !strings.Contains(err.Error(), "--rename") || !strings.Contains(err.Error(), "Claude login") {
		t.Fatalf("rename without --rename: %v", err)
	}
	if n, _ := ProjectName(dir, ""); n != "site-a" {
		t.Fatalf("other commands keep the checkout's name, got %s", n)
	}

	out.Reset()
	if err := g.Init(ctx, InitOptions{Dir: dir, Rename: true}); err != nil {
		t.Fatalf("init --rename: %v\n%s", err, out)
	}
	env := read(t, filepath.Join(config.ProjectDir("site-b"), "agent.env"))
	if !strings.Contains(env, keyGitHub+"=gh\n") || !strings.Contains(env, keyTracker+"=pl\n") {
		t.Fatalf("keys must be copied:\n%s", env)
	}
	if !strings.Contains(out.String(), "hdf project remove --name site-a") {
		t.Fatalf("init must say how to take out the old stack:\n%s", out)
	}

	// Removing the old name leaves the checkout set up as site-b.
	if err := g.Remove(ctx, RemoveOptions{Dir: dir, Name: "site-a", DropWork: true}); err != nil {
		t.Fatal(err)
	}
	if n := setupName(dir); n != "site-b" {
		t.Fatalf("checkout name after removing the old stack: %q", n)
	}
	if role, _ := hostRole(dir); role != "specialist" {
		t.Fatal("removing the old stack must not take the host role")
	}
}
