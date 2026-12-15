package role

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUseActiveClear(t *testing.T) {
	dir := t.TempDir()
	path := Path(dir, "demo")
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	p := Policy{Allowed: true, MaxHours: 4}

	for _, c := range []struct {
		name   string
		p      Policy
		reason string
		d      time.Duration
		proj   string
	}{
		{"not allowed", Policy{MaxHours: 4}, "fix CI", 0, "/w"},
		{"no max", Policy{Allowed: true}, "fix CI", 0, "/w"},
		{"too long", p, "fix CI", 5 * time.Hour, "/w"},
		{"no reason", p, "  ", time.Hour, "/w"},
		{"relative", p, "fix CI", time.Hour, "w"},
	} {
		if _, err := Use(path, c.proj, c.reason, "a person", c.d, c.p, now); err == nil {
			t.Errorf("%s: Use must fail", c.name)
		}
	}

	f, err := Use(path, "/w", "fix\tthe CI\nworkflow", "a person", 0, p, now)
	if err != nil {
		t.Fatal(err)
	}
	if f.ExpiresAt != "2026-12-15T16:00:00Z" || f.Reason != "fix the CI workflow" {
		t.Fatalf("file: %+v", f)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("mode: %v %v", st.Mode(), err)
	}
	if _, left, why := Active(path, "/w", now.Add(time.Hour)); why != "" || left != 3*time.Hour {
		t.Fatalf("active: %s %s", left, why)
	}
	if _, _, why := Active(path, "/other", now); !strings.Contains(why, "another checkout") {
		t.Fatalf("other checkout: %s", why)
	}
	if _, _, why := Active(path, "/w", now.Add(4*time.Hour)); !strings.Contains(why, "expired") {
		t.Fatalf("expired: %s", why)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, why := Active(path, "/w", now); !strings.Contains(why, "mode 644") {
		t.Fatalf("mode: %s", why)
	}
	link := filepath.Join(dir, "roles", "link.json")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, _, why := Active(link, "/w", now); !strings.Contains(why, "not a regular file") {
		t.Fatalf("link: %s", why)
	}
	if ok, err := Clear(path); !ok || err != nil {
		t.Fatalf("clear: %v %v", ok, err)
	}
	if ok, err := Clear(path); ok || err != nil {
		t.Fatalf("clear again: %v %v", ok, err)
	}
	if _, _, why := Active(path, "/w", now); why != "no role file" {
		t.Fatalf("after clear: %s", why)
	}
}

func TestLog(t *testing.T) {
	log := LogPath(t.TempDir(), "demo")
	f := File{ExpiresAt: "2026-12-15T16:00:00Z", By: "a\tperson", Reason: "fix CI"}
	at := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	if err := AppendLog(log, LogLine("use", f, at)); err != nil {
		t.Fatal(err)
	}
	if err := AppendLog(log, LogLine("clear", f, at.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(log); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("log mode: %v %v", st, err)
	}
	b, _ := os.ReadFile(log)
	want := "use\t2026-12-15T12:00:00Z\t2026-12-15T16:00:00Z\ta person\tfix CI\nclear\t2026-12-15T13:00:00Z\t2026-12-15T16:00:00Z\ta person\tfix CI\n"
	if string(b) != want {
		t.Fatalf("log:\n%q\nwant\n%q", b, want)
	}
}
