package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
	"github.com/Avanxo-Technology/hdf/cli/tracker"
	"github.com/Avanxo-Technology/hdf/cli/tracker/trackertest"
)

// fakeTracker makes the commands use an in-memory tracker with one task.
func fakeTracker(t *testing.T) *trackertest.Fake {
	t.Helper()
	f := trackertest.NewFake(tracker.Task{ID: "121", Group: "12", Ticket: "ABC-15", Title: "Servicio", Status: "planned", Kind: "service_page", Units: 1})
	saved := newTracker
	newTracker = func(p config.Profile) (tracker.Tracker, error) {
		if p.Tracker == "" || p.ProjectID != "13" {
			t.Fatalf("profile to the tracker: %+v", p)
		}
		return f, nil
	}
	t.Cleanup(func() { newTracker = saved })
	return f
}

// project builds a project folder with the test organization profile.
func project(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	org, err := os.ReadFile(filepath.Join("testdata", "org-profile.yml"))
	if err != nil {
		t.Fatal(err)
	}
	proj := "meta:\n  level: project\nworkflow:\n  tracker_project_id: 13\nbudget:\n  amount: 300000\n"
	if err := os.MkdirAll(filepath.Join(dir, "hdf"), 0o755); err != nil {
		t.Fatal(err)
	}
	for f, c := range map[string][]byte{"org-profile.yml": org, "profile.yml": []byte(proj)} {
		if err := os.WriteFile(filepath.Join(dir, "hdf", f), c, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestTaskCommandsWithRealProfile(t *testing.T) {
	f := fakeTracker(t)
	t.Setenv("HDF_CONFIG_DIR", t.TempDir())
	t.Setenv("HDF_AGENT_ROLE", "")
	saved := roleFile
	roleFile = filepath.Join(t.TempDir(), "none")
	t.Cleanup(func() { roleFile = saved })
	dir := project(t)
	ctx := context.Background()
	sh := func(args ...string) (int, string, error) {
		var out, errOut bytes.Buffer
		code, err := run(ctx, append(args, "--dir", dir), &out, &errOut)
		return code, out.String() + errOut.String(), err
	}
	// Flags must come before positional arguments for the flag package.
	shp := func(cmd string, flags []string, pos ...string) (int, string, error) {
		var out, errOut bytes.Buffer
		a := append([]string{"task", cmd, "--dir", dir}, flags...)
		code, err := run(ctx, append(a, pos...), &out, &errOut)
		return code, out.String() + errOut.String(), err
	}

	if code, msg, _ := sh("task", "guard"); code != 2 || !strings.Contains(msg, "Ask the person") {
		t.Fatalf("guard without task: %d %q", code, msg)
	}
	if code, msg, err := shp("use", nil, "ABC-15"); code != 0 || err != nil || !strings.Contains(msg, "has no HP") {
		t.Fatalf("use: %d %v %q", code, err, msg)
	}
	if code, _, _ := sh("task", "guard"); code != 0 {
		t.Fatal("guard with a task must pass")
	}
	if code, _, err := shp("move", []string{"--fn", "specialist"}, "planning"); code != 0 || err != nil {
		t.Fatalf("move with the current task: %v", err)
	}
	if code, _, err := shp("move", []string{"--fn", "specialist"}, "ABC-15", "ready"); code != 1 || err == nil || !strings.Contains(err.Error(), "HP") {
		t.Fatalf("ready without HP: %d %v", code, err)
	}
	if code, _, err := shp("move", []string{"--fn", "specialist", "--hp", "5", "--drive", "D3,R2,I2,V4,E3", "--note", "Plan aprobado"}, "ABC-15", "ready"); code != 0 || err != nil {
		t.Fatalf("ready: %v", err)
	}
	t.Setenv("HDF_AGENT_ROLE", "generator")
	if code, msg, err := shp("move", nil, "executing"); code != 0 || err != nil || !strings.Contains(msg, "Fake: in_progress") {
		t.Fatalf("executing as the container's role: %d %v %q", code, err, msg)
	}
	if f.Status("121") != "in_progress" {
		t.Fatalf("tracker status %s", f.Status("121"))
	}
	if code, _, err := shp("move", []string{"--fn", "specialist"}, "ABC-15", "blocked"); code != 2 || err == nil || !strings.Contains(err.Error(), "--fn must be generator") {
		t.Fatalf("agent writing as specialist: %d %v", code, err)
	}
	// The role file wins over the environment, which the agent controls: a
	// generator that empties HDF_AGENT_ROLE still cannot write as evaluator.
	rf := filepath.Join(t.TempDir(), "role")
	if err := os.WriteFile(rf, []byte("generator\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	roleFile = rf
	t.Setenv("HDF_AGENT_ROLE", "")
	if code, _, err := shp("move", []string{"--fn", "evaluator"}, "ABC-15", "blocked"); code != 2 || err == nil || !strings.Contains(err.Error(), "--fn must be generator") {
		t.Fatalf("role file: %d %v", code, err)
	}
	roleFile = filepath.Join(t.TempDir(), "none")
	t.Setenv("HDF_AGENT_ROLE", "generator")
	last := f.Log[len(f.Log)-1]
	if !last.Internal || !strings.HasPrefix(last.Body, "hdf:v1 event=state_change from=ready to=executing fn=generator") {
		t.Fatalf("note: %+v", last)
	}
	if !strings.Contains(f.Log[1].Body, "\nPlan aprobado") {
		t.Fatalf("note text: %q", f.Log[1].Body)
	}
	if code, msg, _ := shp("show", nil, "ABC-15"); code != 0 || !strings.Contains(msg, "HDF state: executing") || !strings.Contains(msg, "America/Bogota") {
		t.Fatalf("show: %q", msg)
	}
	if code, msg, _ := sh("task", "list"); code != 0 || !strings.Contains(msg, "ABC-15") || !strings.Contains(msg, "executing") {
		t.Fatalf("list: %q", msg)
	}
	if code, msg, _ := shp("check", nil, "ABC-15"); code != 0 || !strings.Contains(msg, "all notes are valid") {
		t.Fatalf("check: %d %q", code, msg)
	}
	if code, msg, _ := sh("task", "current"); code != 0 || strings.TrimSpace(msg) != "ABC-15" {
		t.Fatalf("current: %q", msg)
	}
	if code, _, _ := sh("task", "clear"); code != 0 {
		t.Fatal("clear")
	}
	if code, _, _ := sh("task", "guard"); code != 2 {
		t.Fatal("guard after clear must block")
	}
}

func TestUsageAndUnknown(t *testing.T) {
	var out, errOut bytes.Buffer
	if code, err := run(context.Background(), nil, &out, &errOut); code != 0 || err != nil || !strings.Contains(out.String(), "hdf project init") {
		t.Fatalf("usage: %d %v", code, err)
	}
	if code, err := run(context.Background(), []string{"nope"}, &out, &errOut); code != 2 || err == nil {
		t.Fatalf("unknown: %d %v", code, err)
	}
	// A failing command must not exit 0: scripts and hooks rely on it.
	if code, err := run(context.Background(), []string{"project", "init", "--dir", t.TempDir()}, &out, &errOut); code == 0 || err == nil {
		t.Fatalf("failing init: %d %v", code, err)
	}
}

func TestVerdictCommand(t *testing.T) {
	f := fakeTracker(t)
	t.Setenv("HDF_CONFIG_DIR", t.TempDir())
	saved := roleFile
	roleFile = filepath.Join(t.TempDir(), "none")
	t.Cleanup(func() { roleFile = saved })
	dir := project(t)
	ctx := context.Background()
	shp := func(role, cmd string, flags []string, pos ...string) (int, string, error) {
		t.Setenv("HDF_AGENT_ROLE", role)
		var out, errOut bytes.Buffer
		a := append([]string{"task", cmd, "--dir", dir}, flags...)
		code, err := run(ctx, append(a, pos...), &out, &errOut)
		return code, out.String() + errOut.String(), err
	}
	pr := []string{"--result", "pass", "--evidence", "https://example.test/pr/1", "--note", "Criterion 1: ok"}
	for _, step := range []struct {
		role, cmd string
		flags     []string
		pos       []string
	}{
		{"", "move", []string{"--fn", "specialist"}, []string{"ABC-15", "planning"}},
		{"", "move", []string{"--fn", "specialist", "--hp", "1", "--drive", "D1,R1,I1,V1,E1"}, []string{"ABC-15", "ready"}},
		{"generator", "move", nil, []string{"ABC-15", "executing"}},
	} {
		if code, msg, err := shp(step.role, step.cmd, step.flags, step.pos...); code != 0 || err != nil {
			t.Fatalf("%v: %d %v %q", step, code, err, msg)
		}
	}
	if code, _, err := shp("evaluator", "verdict", pr, "ABC-15"); code != 1 || err == nil || !strings.Contains(err.Error(), "evaluating") {
		t.Fatalf("verdict before evaluating: %d %v", code, err)
	}
	if code, _, err := shp("evaluator", "move", []string{"--evidence", "https://example.test/pr/1"}, "ABC-15", "evaluating"); code != 0 || err != nil {
		t.Fatalf("evaluating: %v", err)
	}
	for _, role := range []string{"generator", ""} {
		if code, _, err := shp(role, "verdict", pr, "ABC-15"); code != 2 || err == nil || !strings.Contains(err.Error(), "only the evaluator") {
			t.Fatalf("verdict as %q: %d %v", role, code, err)
		}
	}
	n := len(f.Log)
	code, msg, err := shp("evaluator", "verdict", pr, "ABC-15")
	if code != 0 || err != nil || !strings.Contains(msg, "evaluation pass recorded") || !strings.Contains(msg, "evaluating -> awaiting_review") {
		t.Fatalf("verdict: %d %v %q", code, err, msg)
	}
	attempt, move := f.Log[n], f.Log[len(f.Log)-1]
	if len(f.Log) != n+2 || !attempt.Internal || !strings.HasPrefix(attempt.Body, "hdf:v1 event=attempt from=evaluating to=evaluating fn=evaluator") || !strings.Contains(attempt.Body, "\nresult: pass\nCriterion 1: ok") {
		t.Fatalf("attempt note: %+v", attempt)
	}
	if !move.Internal || !strings.HasPrefix(move.Body, "hdf:v1 event=state_change from=evaluating to=awaiting_review fn=evaluator") {
		t.Fatalf("move note: %+v", move)
	}
	if f.Status("121") != "in_progress" {
		t.Fatalf("awaiting review keeps the tracker status: %s", f.Status("121"))
	}
	if code, msg, _ := shp("", "check", nil, "ABC-15"); code != 0 || !strings.Contains(msg, "all notes are valid") {
		t.Fatalf("check: %d %q", code, msg)
	}
}

func TestCheckFn(t *testing.T) {
	for _, c := range []struct {
		role, fn, want string
	}{
		{"generator", "generator", ""},
		{"generator", "evaluator", "--fn must be generator"},
		{"evaluator", "specialist", "--fn must be evaluator"},
		{"", "specialist", ""},
		{"specialist", "specialist", ""},
		{"", "generator", "hdf agent up --role generator"},
		{"specialist", "evaluator", "hdf agent up --role evaluator"},
		{"", "planner", "agent container"},
	} {
		err := checkFn(c.role, c.fn)
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("role %q fn %q: %v", c.role, c.fn, err)
		}
	}
}

func TestRole(t *testing.T) {
	saved := roleFile
	roleFile = filepath.Join(t.TempDir(), "none")
	t.Cleanup(func() { roleFile = saved })
	t.Setenv("HDF_CONFIG_DIR", t.TempDir())
	proj := t.TempDir()
	if err := os.MkdirAll(filepath.Join(proj, "hdf"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(proj, "hdf", name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("org-profile.yml", "isolation: { host_role: specialist, maintainer: { allowed: false, max_hours: 4 } }\n")
	write("profile.yml", "meta: { name: demo }\n")
	runIt := func(args ...string) (string, error) {
		var out bytes.Buffer
		_, err := run(context.Background(), append([]string{"role"}, append(args, "--dir", proj)...), &out, &out)
		return out.String(), err
	}
	if _, err := runIt("use", "maintainer", "--reason", "fix CI"); err == nil || !strings.Contains(err.Error(), "does not allow") {
		t.Fatalf("not allowed: %v", err)
	}
	write("org-profile.yml", "isolation: { host_role: specialist, maintainer: { allowed: true, max_hours: 4 } }\n")
	if _, err := runIt("use", "maintainer", "--reason", "fix CI", "--for", "5h"); err == nil {
		t.Fatal("longer than max_hours must fail")
	}
	out, err := runIt("use", "maintainer", "--reason", "fix CI", "--for", "2h", "--by", "a person")
	if err != nil || !strings.Contains(out, "role: maintainer until") {
		t.Fatalf("use: %v\n%s", err, out)
	}
	st, err := os.Stat(filepath.Join(os.Getenv("HDF_CONFIG_DIR"), "roles", "demo.json"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("role file: %v %v", st, err)
	}
	if out, _ := runIt("show"); !strings.Contains(out, "role: maintainer, 2h0m0s left") && !strings.Contains(out, "role: maintainer, 1h59m") {
		t.Fatalf("show: %s", out)
	}
	if out, err := runIt("clear"); err != nil || !strings.Contains(out, "back to specialist") {
		t.Fatalf("clear: %v %s", err, out)
	}
	log, _ := os.ReadFile(filepath.Join(os.Getenv("HDF_CONFIG_DIR"), "roles", "demo.log"))
	if lines := strings.Split(strings.TrimSpace(string(log)), "\n"); len(lines) != 2 || !strings.HasPrefix(lines[0], "use\t") || !strings.HasPrefix(lines[1], "clear\t") {
		t.Fatalf("log: %q", log)
	}
	rf := filepath.Join(t.TempDir(), "role")
	if err := os.WriteFile(rf, []byte("generator\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	roleFile = rf
	if _, err := runIt("use", "maintainer", "--reason", "x"); err == nil || !strings.Contains(err.Error(), "never in the agent container") {
		t.Fatalf("container: %v", err)
	}
}

func TestTaskHelp(t *testing.T) {
	var out, errOut bytes.Buffer
	for _, a := range []string{"--help", "-h", "help"} {
		out.Reset()
		if n, err := runTask(context.Background(), []string{a}, &out, &errOut); n != 0 || err != nil || !strings.Contains(out.String(), "remark") {
			t.Fatalf("%s: %d %v %q", a, n, err, out.String())
		}
	}
}

func TestTaskReleaseRefusedInTheAgent(t *testing.T) {
	t.Setenv("HDF_AGENT_ROLE", "generator")
	var out, errOut bytes.Buffer
	n, err := runTask(context.Background(), []string{"release", "--event", "deployment", "--content", "3f2a9c1", "--evidence", "https://example.test/d/1", "ABC-15"}, &out, &errOut)
	if n != 2 || err == nil || !strings.Contains(err.Error(), "the agent never writes release notes") {
		t.Fatalf("%d %v", n, err)
	}
}
