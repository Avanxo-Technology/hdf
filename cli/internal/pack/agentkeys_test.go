package pack

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
)

const keysProfile = projectProfile + `isolation:
  network_allowlist: [qa.example.test, cms.example.test]
  keys: { CMS_TOKEN: { hosts: [cms.example.test], header: Api-Key } }
environments: { qa: { url: "https://qa.example.test/x" } }
`

func TestTheAgentGetsPlaceholders(t *testing.T) {
	g, _, _ := setup(t)
	dir := profiledProject(t, orgProfile, keysProfile)
	if err := initUntilCheck(context.Background(), g, InitOptions{Dir: dir, MoveEnv: true}); err != nil {
		t.Fatal(err)
	}
	if p := notReady(t, Check(dir)); !strings.Contains(p[0], "CMS_TOKEN missing") {
		t.Fatalf("a key the profile declares is needed: %q", p)
	}
	setKeys(t, "site-a", map[string]string{keyAPI: "real-1", keyForge: "real-2", keyTracker: "real-3", keyQA: "user:real-4", "CMS_TOKEN": "real-5"})
	if err := Check(dir); err != nil {
		t.Fatal(err)
	}
	s, err := config.LoadSetup(dir)
	if err != nil {
		t.Fatal(err)
	}
	k, err := ReadAgentKeys(filepath.Join(config.ProjectDir("site-a"), "agent.env"), s)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "agent.env")
	if err := k.Env.Write(out); err != nil {
		t.Fatal(err)
	}
	text := read(t, out)
	if strings.Contains(text+k.JSON(), "real-") {
		t.Fatalf("a key leaks:\n%s\n%s", text, k.JSON())
	}
	for _, want := range []string{"GH_TOKEN=hdf-placeholder-GH_TOKEN\n", "CMS_TOKEN=hdf-placeholder-CMS_TOKEN\n",
		"QA_BASIC_AUTH=hdf-placeholder-QA_BASIC_AUTH:hdf-placeholder-QA_BASIC_AUTH\n", "GIT_AUTHOR_EMAIL=agent@example.test\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("lacks %q:\n%s", want, text)
		}
	}
	if got := strings.Join(k.Hosts(), " "); got != "api.anthropic.com api.github.com cms.example.test github.com platform.claude.com qa.example.test tracker.example.test uploads.github.com" {
		t.Fatalf("hosts %s", got)
	}
	if !strings.Contains(k.JSON(), `{"name":"GH_TOKEN","hosts":["github.com","api.github.com","uploads.github.com"],"headers":["authorization","x-api-key","private-token"],"strict":true,"user":"x-access-token"}`) ||
		!strings.Contains(k.JSON(), `{"name":"CMS_TOKEN","hosts":["cms.example.test"],"headers":["api-key"],"strict":false}`) {
		t.Fatal(k.JSON())
	}
	if !strings.Contains(string(KeysProgram()), `PREFIX = "`+placeholderPrefix+`"`) {
		t.Fatal("keys.py has another placeholder")
	}
}

func TestKeyProblems(t *testing.T) {
	for _, c := range []struct {
		name, profile string
		keys          map[string]string
		want          string
	}{
		{"a key without a host", projectProfile, map[string]string{"CMS_TOKEN": "x"}, "agent.env has CMS_TOKEN, but no host for it"},
		{"QA without a site", projectProfile, map[string]string{keyQA: "u:p"}, "no environments.qa.url"},
		{"QA on another port", strings.Replace(keysProfile, "qa.example.test/x", "qa.example.test:8443/x", 1), map[string]string{keyQA: "u:p", "CMS_TOKEN": "x"}, "another port"},
		{"a tracker on another port", projectProfile + "workflow: { tracker_options: { url: \"https://tracker.example.test:8443/x\" } }\n", nil, "port 443"},
		{"a host off the list", strings.Replace(keysProfile, ", cms.example.test]", "]", 1), map[string]string{"CMS_TOKEN": "x"}, "hdf firewall add cms.example.test"},
		{"the forge's token", strings.Replace(keysProfile, "CMS_TOKEN", keyForge, 1), nil, "hdf already decides where GH_TOKEN goes"},
	} {
		t.Run(c.name, func(t *testing.T) {
			g, _, _ := setup(t)
			dir := profiledProject(t, orgProfile, c.profile)
			if err := initUntilCheck(context.Background(), g, InitOptions{Dir: dir, MoveEnv: true}); err != nil {
				t.Fatal(err)
			}
			fillKeys(t)
			setKeys(t, "site-a", c.keys)
			if p := strings.Join(notReady(t, Check(dir)), "\n"); !strings.Contains(p, c.want) || strings.Contains(p, "u:p") {
				t.Fatalf("problems %s", p)
			}
		})
	}
}

func TestIsolationKeysRejects(t *testing.T) {
	for _, bad := range []string{"{ ANTHROPIC_API_KEY: { hosts: [a.example.test] } }", "{ cms: { hosts: [a.example.test] } }", "{ CMS_TOKEN: {} }",
		"{ CMS_TOKEN: { hosts: ['*.example.test'] } }", "{ CMS_TOKEN: { hosts: [a.example.test], header: Origin } }"} {
		dir := profiledProject(t, orgProfile, strings.Replace(keysProfile, "{ CMS_TOKEN: { hosts: [cms.example.test], header: Api-Key } }", bad, 1))
		if _, err := config.LoadSetup(dir); err == nil || !strings.Contains(err.Error(), "isolation.keys") {
			t.Fatalf("%s: %v", bad, err)
		}
	}
}

// git does not show a change to .devcontainer/.env, which names the folders
// that hdf mounts.
func TestCheckRefusesOtherPathsOfThisMachine(t *testing.T) {
	g, _, _ := setup(t)
	dir := profiledProject(t, orgProfile, projectProfile)
	if err := initUntilCheck(context.Background(), g, InitOptions{Dir: dir, MoveEnv: true}); err != nil {
		t.Fatal(err)
	}
	setKeys(t, "site-a", map[string]string{keyAPI: "a", keyForge: "b", keyTracker: "c"})
	if err := Check(dir); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, ".devcontainer", ".env")
	for name, path := range map[string]string{"HDF_PLUGINS": config.ProjectDir("site-a"), "HDF_BIN": config.Dir() + "/bin/../projects", "HDF_ADAPTERS": "/etc", "HDF_AGENT_ENV": "/etc/hosts"} {
		env, err := config.ReadEnv(file)
		if err != nil {
			t.Fatal(err)
		}
		own := env.Values[name]
		env.Set(name, path)
		if err := env.Write(file); err != nil {
			t.Fatal(err)
		}
		if p := strings.Join(notReady(t, Check(dir)), "\n"); !strings.Contains(p, name+" is ") {
			t.Errorf("%s: %s", name, p)
		}
		env.Set(name, own)
		if err := env.Write(file); err != nil {
			t.Fatal(err)
		}
	}
}
