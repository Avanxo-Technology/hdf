package org

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// cliSource is this module's folder: adapters build against it.
func cliSource(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.test", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.test")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

const adapterMain = `package main

import (
	"context"
	"os"

	"github.com/Avanxo-Technology/hdf/cli/tracker"
	"github.com/Avanxo-Technology/hdf/cli/tracker/trackertest"
)

func main() {
	os.Exit(tracker.Serve(context.Background(), os.Stdin, os.Stdout, func(tracker.Config) (tracker.Tracker, error) {
		return &trackertest.Fake{Desc: tracker.Description{Name: "Acme", TokenEnv: "HDF_ACME_TOKEN"}}, nil
	}))
}
`

// pack makes a git repository with an organization pack named acme: one
// plugin of its own, the HDF core as a remote plugin, and one adapter.
func pack(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, ManifestFile), "name: acme\nadapters: [adapters/acme]\n")
	write(t, filepath.Join(dir, ".claude-plugin", "marketplace.json"), `{"name":"acme","plugins":[
  {"name":"hdf","source":{"source":"github","repo":"Guarapo/hdf-claude","sha":"0123456789abcdef0123456789abcdef01234567"}},
  {"name":"acme-profile","source":"./plugins/acme-profile"}]}`)
	write(t, filepath.Join(dir, "plugins", "acme-profile", ".claude-plugin", "plugin.json"), `{"name":"acme-profile"}`)
	write(t, filepath.Join(dir, "plugins", "acme-profile", "profile", "org-profile.yml"), "meta: {level: org}\n")
	write(t, filepath.Join(dir, "adapters", "acme", "go.mod"), "module example.test/acme\n\ngo 1.24\n\nrequire github.com/Avanxo-Technology/hdf/cli v0.0.0\n")
	write(t, filepath.Join(dir, "adapters", "acme", "main.go"), adapterMain)
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "pack")
	return dir
}

// machine is a config dir where make install staged the HDF core.
func machine(t *testing.T) (*Orgs, *bytes.Buffer) {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "plugins", "hdf", ".claude-plugin", "plugin.json"), `{"name":"hdf"}`)
	var out bytes.Buffer
	return &Orgs{Dir: dir, Source: cliSource(t), Out: &out}, &out
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	return err == nil
}

func TestAddInstallsPluginsAndAdapters(t *testing.T) {
	if testing.Short() {
		t.Skip("builds an adapter")
	}
	ctx := context.Background()
	o, out := machine(t)
	src := pack(t)
	// The CLI source sits under a folder with a go.work, as in a pack's CI.
	parent := t.TempDir()
	if err := os.Symlink(o.Source, filepath.Join(parent, "cli")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(parent, "go.work"), "go 1.24\n\nuse ./cli\n")
	o.Source = filepath.Join(parent, "cli")
	if err := o.Add(ctx, src); err != nil {
		t.Fatal(err)
	}
	if !exists(t, filepath.Join(o.Dir, "plugins", "acme-profile", "profile", "org-profile.yml")) {
		t.Error("the pack's plugin is not staged")
	}
	for _, sys := range o.systems() {
		if !exists(t, filepath.Join(o.Dir, "adapters", sys, "hdf-tracker-acme")) {
			t.Errorf("no adapter for %s", sys)
		}
	}
	host := filepath.Join(o.Dir, "adapters", runtime.GOOS+"-"+runtime.GOARCH, "hdf-tracker-acme")
	cmd := exec.Command(host)
	cmd.Stdin = strings.NewReader(`{"protocol":"hdf-tracker/v1","op":"describe"}`)
	got, err := cmd.Output()
	if err != nil || !strings.Contains(string(got), "HDF_ACME_TOKEN") {
		t.Errorf("the adapter does not describe itself: %v %s", err, got)
	}
	r, err := o.Read("acme")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(r.Plugins, ",") != "acme-profile" || strings.Join(r.Kept, ",") != "hdf" || strings.Join(r.Adapters, ",") != "acme" {
		t.Errorf("record = %+v", r)
	}
	if !strings.Contains(out.String(), "kept from make install: hdf") {
		t.Errorf("output = %s", out)
	}

	if err := o.Add(ctx, src); err == nil || !strings.Contains(err.Error(), "already added") {
		t.Errorf("second add: %v", err)
	}

	// A new commit in the pack reaches the machine with update.
	write(t, filepath.Join(src, "plugins", "acme-profile", "profile", "org-profile.yml"), "meta: {level: org, version: 2}\n")
	git(t, src, "commit", "-q", "-am", "v2")
	if err := o.Update(ctx, "acme"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(o.Dir, "plugins", "acme-profile", "profile", "org-profile.yml"))
	if !strings.Contains(string(b), "version: 2") {
		t.Errorf("update kept the old profile: %s", b)
	}

	if err := o.Remove("acme"); err != nil {
		t.Fatal(err)
	}
	if exists(t, filepath.Join(o.Dir, "plugins", "acme-profile")) || exists(t, host) || exists(t, filepath.Join(o.Dir, "orgs", "acme")) {
		t.Error("remove left files")
	}
	if !exists(t, filepath.Join(o.Dir, "plugins", "hdf")) {
		t.Error("remove took the HDF core away")
	}
}

func TestAddRefusesAPackWithoutItsRemotePlugins(t *testing.T) {
	o, _ := machine(t)
	if err := os.RemoveAll(filepath.Join(o.Dir, "plugins", "hdf")); err != nil {
		t.Fatal(err)
	}
	err := o.Add(context.Background(), pack(t))
	if err == nil || !strings.Contains(err.Error(), "make install") {
		t.Errorf("err = %v", err)
	}
	if names, _ := o.Names(); len(names) != 0 {
		t.Errorf("a pack that did not install stays: %v", names)
	}
}

func TestReadManifestRefusesPathsOutsideThePack(t *testing.T) {
	for _, m := range []string{
		"name: acme\nadapters: [../x]\n",
		"name: acme\nmarketplace: /etc/x.json\n",
		"name: Acme Corp\n",
	} {
		dir := t.TempDir()
		write(t, filepath.Join(dir, ManifestFile), m)
		if _, err := ReadManifest(dir); err == nil {
			t.Errorf("accepted %q", m)
		}
	}
	if _, err := ReadManifest(t.TempDir()); err == nil || !strings.Contains(err.Error(), "not an organization pack") {
		t.Errorf("no manifest: %v", err)
	}
}

func TestGitURL(t *testing.T) {
	if got := gitURL("Acme/hdf-acme"); got != "https://github.com/Acme/hdf-acme.git" {
		t.Errorf("owner/repo = %s", got)
	}
	if got := gitURL("git@github.com:Acme/x.git"); got != "git@github.com:Acme/x.git" {
		t.Errorf("ssh = %s", got)
	}
}

// publishDist makes the pack's hdf-dist branch from a dist folder, as the
// pack's CI does.
func publishDist(t *testing.T, packDir, dist string) {
	t.Helper()
	git(t, dist, "init", "-q", "-b", DistBranch)
	git(t, dist, "add", ".")
	git(t, dist, "commit", "-q", "-m", "adapters")
	git(t, packDir, "fetch", "-q", dist, "+"+DistBranch+":"+DistBranch)
}

func TestDistInstallsWithoutGo(t *testing.T) {
	if testing.Short() {
		t.Skip("builds an adapter")
	}
	ctx := context.Background()
	src := pack(t)
	builder, _ := machine(t)
	dist := t.TempDir()
	// As the pack's CI runs it: hdf org dist --dir . from the pack's folder.
	t.Chdir(src)
	if err := builder.Dist(ctx, ".", dist); err != nil {
		t.Fatal(err)
	}
	for _, sys := range DistSystems {
		if !exists(t, filepath.Join(dist, "acme", sys, "hdf-tracker-acme")) {
			t.Fatalf("dist has no %s build", sys)
		}
	}
	publishDist(t, src, dist)

	// A machine installed from a release: no Go source to build with.
	o, out := machine(t)
	o.Source = ""
	if err := o.Add(ctx, src); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	host := runtime.GOOS + "-" + runtime.GOARCH
	want, _ := os.ReadFile(filepath.Join(dist, "acme", host, "hdf-tracker-acme"))
	got, err := os.ReadFile(filepath.Join(o.Dir, "adapters", host, "hdf-tracker-acme"))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("installed adapter differs from the built one: %v", err)
	}
	if !strings.Contains(out.String(), "built adapter from the pack's hdf-dist branch") {
		t.Fatalf("output:\n%s", out)
	}

	// The adapter's code changes and its built copy is not published yet:
	// without Go the update stops and says why.
	write(t, filepath.Join(src, "adapters", "acme", "extra.go"), "package main\n")
	git(t, src, "add", ".")
	git(t, src, "commit", "-q", "-m", "change")
	err = o.Update(ctx, "acme")
	if err == nil || !strings.Contains(err.Error(), "is for other code") || !strings.Contains(err.Error(), "Go and the hdf source are not installed") || !strings.Contains(err.Error(), "stays installed") {
		t.Fatalf("update: %v", err)
	}
	// The machine keeps the adapter of the commit that installed.
	if got, err := os.ReadFile(filepath.Join(o.Dir, "adapters", host, "hdf-tracker-acme")); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("the adapter is gone after a failed update: %v", err)
	}
}

func TestDistRefusesUncommittedAdapters(t *testing.T) {
	src := pack(t)
	write(t, filepath.Join(src, "adapters", "acme", "extra.go"), "package main\n")
	o, _ := machine(t)
	if err := o.Dist(context.Background(), src, t.TempDir()); err == nil || !strings.Contains(err.Error(), "not committed") {
		t.Fatalf("dist: %v", err)
	}
}
