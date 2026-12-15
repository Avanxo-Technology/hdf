package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func profiles(t *testing.T, org, proj string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "hdf"), 0o755); err != nil {
		t.Fatal(err)
	}
	for f, c := range map[string]string{"org-profile.yml": org, "profile.yml": proj} {
		if err := os.WriteFile(filepath.Join(dir, "hdf", f), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestLoadSetup(t *testing.T) {
	org := "repository: { branches: { work: REQUIRED, qa: REQUIRED }, agent_author: { email: agent@example.test } }\n" +
		"isolation: { host_role: specialist, agent_workspace: own_clone, agent_auth: session, agent_permission_mode: acceptEdits }\n" +
		"workflow: { tracker_adapter: plane, tracker_host: plane.example.test, tracker_project_id: REQUIRED, tracker_options: { workspace: acme, bots: a } }\n"
	proj := "meta: { name: site-a }\nrepository: { repo: acme/site-a, branches: { work: [\"feature/*\", \"fix/*\"], qa: development } }\n" +
		"workflow: { tracker_project_id: 42, tracker_options: { bots: b } }\n"
	s, err := LoadSetup(profiles(t, org, proj))
	if err != nil {
		t.Fatal(err)
	}
	want := Setup{Name: "site-a", Forge: "github", Repo: "acme/site-a", WorkBranches: []string{"feature/*", "fix/*"}, QABranches: []string{"development"},
		HostRole: "specialist", AgentWorkspace: WorkspaceOwnClone, AgentAuth: AuthSession, AgentPermissionMode: "acceptEdits",
		Tracker: "plane", TrackerConfig: map[string]string{"host": "plane.example.test", "project": "42", "workspace": "acme", "bots": "b"},
		AgentName: "HDF Agent", AgentEmail: "agent@example.test"}
	if !reflect.DeepEqual(s, want) {
		t.Fatalf("got %+v", s)
	}

	// Without the keys: no host role, the developer's checkout, branches from the org.
	s, err = LoadSetup(profiles(t, "repository: { branches: { work: REQUIRED } }\n", "meta: {}\n"))
	if err != nil || s.AgentWorkspace != WorkspaceCheckout || s.HostRole != "" || s.AgentAuth != AuthAPIKey || s.ProjectAgentAuth || !reflect.DeepEqual(s.WorkBranches, []string{"REQUIRED"}) || s.QABranches != nil {
		t.Fatalf("got %+v %v", s, err)
	}

	// The forge and the repository come from either file; the project wins.
	s, err = LoadSetup(profiles(t, "repository: { forge: gitlab, branches: { qa: development } }\n", "meta: {}\nrepository: { repo: group/site }\n"))
	if err != nil || s.Forge != "gitlab" || s.Repo != "group/site" || !reflect.DeepEqual(s.QABranches, []string{"development"}) {
		t.Fatalf("got %+v %v", s, err)
	}
}

func TestLoadSetupRejects(t *testing.T) {
	for _, c := range []struct{ proj, want string }{
		{"isolation: { agent_workspace: shared }\n", "agent_workspace"},
		{"isolation: { host_role: generator }\n", "host_role"},
		{"isolation: { agent_auth: codex }\n", "agent_auth"},
		{"isolation: { agent_permission_mode: yolo }\n", "agent_permission_mode \"yolo\": use one of"},
		{"repository: { branches: { work: [1] } }\n", "repository.branches.work"},
		{"github: { repo: acme/site-a }\n", "move it to repository"},
		{"repository: { branches: { qa: { name: x } } }\n", "repository.branches.qa"},
	} {
		if _, err := LoadSetup(profiles(t, "meta: {}\n", c.proj)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%q: err = %v", c.proj, err)
		}
	}
}

func TestLoadSetupQAOrigin(t *testing.T) {
	for url, want := range map[string]string{
		"":                                 "",
		"REQUIRED":                         "",
		"https://QA.example.test/path?x=1": "https://qa.example.test",
		"https://qa.example.test:443":      "https://qa.example.test",
		"https://qa.example.test:8443":     "https://qa.example.test:8443",
	} {
		s, err := LoadSetup(profiles(t, "meta: {}\n", "environments: { qa: { url: \""+url+"\", cost: REQUIRED } }\n"))
		if err != nil || s.QAOrigin != want {
			t.Errorf("%q: got %q %v, want %q", url, s.QAOrigin, err, want)
		}
	}
	for _, url := range []string{"http://qa.example.test", "qa.example.test", "https://user:hunter2@qa.example.test"} {
		_, err := LoadSetup(profiles(t, "meta: {}\n", "environments: { qa: { url: \""+url+"\" } }\n"))
		if err == nil || !strings.Contains(err.Error(), "environments.qa.url") || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%q: err = %v", url, err)
		}
	}
}

func TestRecordAgentAuth(t *testing.T) {
	// Under an existing isolation block, with its indent; comments stay.
	proj := "# project\nmeta: { name: site-a }\n\nisolation:\n    # QA hosts\n    network_allowlist: [qa.example.com]\n\nexceptions: []\n"
	dir := profiles(t, "meta: {}\n", proj)
	if err := RecordAgentAuth(dir, AuthSession); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "hdf", "profile.yml"))
	if !strings.Contains(string(b), "isolation:\n    agent_auth: session") || !strings.Contains(string(b), "# QA hosts") || !strings.Contains(string(b), "# project") {
		t.Fatalf("profile:\n%s", b)
	}
	s, err := LoadSetup(dir)
	if err != nil || s.AgentAuth != AuthSession || !s.ProjectAgentAuth || len(s.WorkBranches) != 0 {
		t.Fatalf("got %+v %v", s, err)
	}

	// Without an isolation block: a new one at the end.
	dir = profiles(t, "meta: {}\n", "meta: { name: site-a }\n")
	if err := RecordAgentAuth(dir, AuthAPIKey); err != nil {
		t.Fatal(err)
	}
	if s, err := LoadSetup(dir); err != nil || s.AgentAuth != AuthAPIKey {
		t.Fatalf("got %+v %v", s, err)
	}

	// A flow-style isolation map is left for a person.
	dir = profiles(t, "meta: {}\n", "isolation: { host_role: specialist }\n")
	if err := RecordAgentAuth(dir, AuthSession); err == nil {
		t.Fatal("a flow-style block must not be rewritten")
	}
	if err := RecordAgentAuth(dir, "codex"); err == nil {
		t.Fatal("unknown value")
	}
}

func TestLoadProfileHandoff(t *testing.T) {
	org := "workflow: { tracker_adapter: fake, tracker_project_id: 1, timezone: UTC, states: { ready: todo }, handoff: { generator_to_evaluator: automatic } }\ntelemetry: { sink: fake-internal-notes }\n"
	p, err := LoadProfile(profiles(t, org, "meta: {}\n"))
	if err != nil || p.Handoff != HandoffAutomatic {
		t.Fatalf("org: %q %v", p.Handoff, err)
	}
	p, err = LoadProfile(profiles(t, org, "workflow: { handoff: { generator_to_evaluator: manual } }\n"))
	if err != nil || p.Handoff != "manual" {
		t.Fatalf("the project wins: %q %v", p.Handoff, err)
	}
}
