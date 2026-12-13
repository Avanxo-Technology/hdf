package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func hostProfiles(t *testing.T, org, proj string) string {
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

func TestHostOf(t *testing.T) {
	for in, want := range map[string]string{
		"https://CDN.jsdelivr.net/npm/x.js?a=1": "cdn.jsdelivr.net",
		"fonts.googleapis.com":                  "fonts.googleapis.com",
		"http://user@api.example.com:8443/v1":   "api.example.com",
		"example.com.":                          "example.com",
	} {
		if got, err := HostOf(in); err != nil || got != want {
			t.Fatalf("%s: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"*.example.com", "localhost", "10.0.0.1", "exa mple.com", ""} {
		if _, err := HostOf(in); err == nil {
			t.Fatalf("%q must be refused", in)
		}
	}
}

func TestLoadHostsAndAllows(t *testing.T) {
	dir := profiles(t, `isolation:
  network_allowlist: ["*.apps.example.org", fonts.googleapis.com]
data:
  authorized_destinations: [https://hooks.example.org/in]
`, `isolation: { network_allowlist: [site.apps.example.org] }
`)
	h, err := LoadHosts(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !h.OrgBound || !slices.Equal(h.Org, []string{"fonts.googleapis.com", "hooks.example.org"}) || !slices.Equal(h.Project, []string{"site.apps.example.org"}) {
		t.Fatalf("%+v", h)
	}
	if ok, by := h.Allows("x.apps.example.org"); !ok || by != "*.apps.example.org" {
		t.Fatalf("pattern: %v %q", ok, by)
	}
	if ok, _ := h.Allows("evil.com"); ok {
		t.Fatal("a host outside the organization's entries")
	}
	if ok, _ := h.Allows("apps.example.org.evil.com"); ok {
		t.Fatal("a pattern matches the whole host")
	}

	// Without the key the organization bounds nothing; an empty list allows nothing.
	if h, _ := LoadHosts(profiles(t, "meta: { level: org }\n", "meta: { level: project }\n")); h.OrgBound {
		t.Fatal("no key: not bound")
	} else if ok, _ := h.Allows("any.example.com"); !ok {
		t.Fatal("no key: any host")
	}
	if h, _ := LoadHosts(profiles(t, "isolation: { network_allowlist: [] }\n", "meta: {}\n")); !h.OrgBound {
		t.Fatal("empty list: bound")
	} else if ok, _ := h.Allows("any.example.com"); ok {
		t.Fatal("empty list: no host")
	}
	// REQUIRED is not a list: the core skips the check, so does hdf.
	if h, err := LoadHosts(profiles(t, "isolation: { network_allowlist: REQUIRED }\n", "meta: {}\n")); err != nil || h.OrgBound {
		t.Fatalf("REQUIRED: %+v %v", h, err)
	}
}

func TestSetProjectHosts(t *testing.T) {
	const head = "# The project's profile.\nmeta:\n  level: project\n\n"
	for name, c := range map[string]struct{ before, after string }{
		"no isolation block": {head + "repository: { repo: a/b }\n",
			head + "repository: { repo: a/b }\n\nisolation:\n  network_allowlist: [cdn.example.com, api.example.com]" + allowlistNote + "\n"},
		"block without the key": {head + "isolation:\n  # how the agent signs in\n  agent_auth: session\nrepository: {}\n",
			head + "isolation:\n  network_allowlist: [cdn.example.com, api.example.com]" + allowlistNote + "\n  # how the agent signs in\n  agent_auth: session\nrepository: {}\n"},
		"flow list with a comment": {head + "isolation:\n  agent_auth: session\n  network_allowlist: [cdn.example.com]  # fonts\n",
			head + "isolation:\n  agent_auth: session\n  network_allowlist: [cdn.example.com, api.example.com]  # fonts\n"},
		"block list": {head + "isolation:\n  network_allowlist:\n    - cdn.example.com\n    # old\n    - old.example.com\n  agent_auth: session\n",
			head + "isolation:\n  network_allowlist: [cdn.example.com, api.example.com]\n  agent_auth: session\n"},
		"indentless block list": {head + "isolation:\n  network_allowlist:\n  - old.example.com\n  agent_auth: session\n",
			head + "isolation:\n  network_allowlist: [cdn.example.com, api.example.com]\n  agent_auth: session\n"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := profiles(t, "meta: { level: org }\n", c.before)
			if err := SetProjectHosts(dir, []string{"cdn.example.com", "api.example.com"}); err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(filepath.Join(dir, "hdf", "profile.yml"))
			if string(b) != c.after {
				t.Fatalf("got:\n%s\nwant:\n%s", b, c.after)
			}
		})
	}
	// A flow mapping: the tree is edited; the other keys stay.
	dir := profiles(t, "meta: { level: org }\n", "# keep me\nisolation: { agent_auth: session }\n")
	if err := SetProjectHosts(dir, []string{"cdn.example.com"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "hdf", "profile.yml"))
	if s := string(b); !strings.Contains(s, "# keep me") || !strings.Contains(s, "agent_auth: session") || !strings.Contains(s, "network_allowlist: [cdn.example.com]") {
		t.Fatalf("flow mapping:\n%s", s)
	}
	// Removing the last host leaves an empty list.
	if err := SetProjectHosts(dir, nil); err != nil {
		t.Fatal(err)
	}
	if h, _ := LoadHosts(dir); len(h.ProjectList) != 0 {
		t.Fatalf("empty: %q", h.ProjectList)
	}
}
