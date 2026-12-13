package pack

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
)

func TestFirewallAddListRemove(t *testing.T) {
	g, _, out := setup(t)
	ctx := context.Background()
	org := orgProfile + "  network_allowlist: [\"*.apps.example.org\", fonts.googleapis.com]\n"
	dir := profiledProject(t, org, projectProfile)
	if err := initUntilCheck(ctx, g, InitOptions{Dir: dir, MoveEnv: true}); err != nil {
		t.Fatal(err)
	}
	fillKeys(t)
	allow := filepath.Join(dir, ".devcontainer", allowlistFile)
	if got := read(t, allow); !strings.Contains(got, "\nfonts.googleapis.com\n") || strings.Contains(got, "*") {
		t.Fatalf("init writes the organization's hosts, not its patterns:\n%s", got)
	}
	if err := Check(dir); err != nil {
		t.Fatalf("check: %v", err)
	}

	// Within the organization's patterns: added from a URL.
	out.Reset()
	if err := g.FirewallAdd(dir, "https://Site.apps.example.org/path?x=1"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, filepath.Join(dir, "hdf", "profile.yml")), "network_allowlist: [site.apps.example.org]") ||
		!strings.Contains(read(t, allow), "\nsite.apps.example.org\n") {
		t.Fatalf("add:\n%s", out)
	}
	if err := Check(dir); err != nil {
		t.Fatalf("check after add: %v", err)
	}

	// Outside them: refused, nothing written.
	err := g.FirewallAdd(dir, "cdn.jsdelivr.net")
	if err == nil || !strings.Contains(err.Error(), "does not let projects reach cdn.jsdelivr.net") || !strings.Contains(err.Error(), "*.apps.example.org, fonts.googleapis.com") {
		t.Fatalf("outside: %v", err)
	}
	if strings.Contains(read(t, filepath.Join(dir, "hdf", "profile.yml")), "jsdelivr") {
		t.Fatal("a refused host must not be written")
	}
	// The organization's own host: nothing to add, nothing to remove.
	if err := g.FirewallAdd(dir, "fonts.googleapis.com"); err != nil {
		t.Fatal(err)
	}
	if err := g.FirewallRemove(dir, "fonts.googleapis.com"); err == nil || !strings.Contains(err.Error(), "only its profile can close it") {
		t.Fatalf("remove org host: %v", err)
	}

	out.Reset()
	if err := g.FirewallList(dir); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"api.anthropic.com", "hdf (Claude Code)", "api.github.com", "forge github", "tracker.example.test", "tracker",
		"fonts.googleapis.com", "organization profile", "site.apps.example.org", "project profile", "may add hosts that match: *.apps.example.org, fonts.googleapis.com"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("list lacks %q:\n%s", want, out)
		}
	}

	if err := g.FirewallRemove(dir, "site.apps.example.org"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read(t, allow), "site.apps.example.org") {
		t.Fatal("remove writes the list again")
	}
	if err := g.FirewallRemove(dir, "site.apps.example.org"); err == nil {
		t.Fatal("removing twice")
	}
}

func TestFirewallEditByHandNeedsInit(t *testing.T) {
	g, _, _ := setup(t)
	ctx := context.Background()
	dir := profiledProject(t, orgProfile, projectProfile)
	if err := initUntilCheck(ctx, g, InitOptions{Dir: dir, MoveEnv: true}); err != nil {
		t.Fatal(err)
	}
	fillKeys(t)
	// The organization sets no list: a project adds any host.
	if err := config.SetProjectHosts(dir, []string{"cdn.example.com"}); err != nil {
		t.Fatal(err)
	}
	if problems := notReady(t, Check(dir)); !strings.Contains(strings.Join(problems, "\n"), ".devcontainer/allowlist.txt") {
		t.Fatalf("a profile edited by hand: %q", problems)
	}
	if err := initUntilCheck(ctx, g, InitOptions{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	if err := Check(dir); err != nil || !strings.Contains(read(t, filepath.Join(dir, ".devcontainer", allowlistFile)), "\ncdn.example.com\n") {
		t.Fatalf("after init: %v", err)
	}
}

func TestRefuseAgentSession(t *testing.T) {
	t.Setenv("HDF_AGENT_ROLE", "generator")
	if err := RefuseAgentSession(); err == nil {
		t.Fatal("an agent's session must not change the firewall")
	}
	t.Setenv("HDF_AGENT_ROLE", "")
	if err := RefuseAgentSession(); err != nil {
		t.Fatal(err)
	}
}
