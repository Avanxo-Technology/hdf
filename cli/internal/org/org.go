// Package org installs organization packs: a git repository with an
// hdf-org.yml manifest, the organization's Claude Code marketplace (its
// profile plugin and skills) and its tracker adapters. `hdf org add URL`
// clones it with the person's git credentials, so a private pack installs
// only for people with access to its repository.
package org

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Avanxo-Technology/hdf/cli/tracker"
)

// ManifestFile is the manifest at the root of an organization pack.
const ManifestFile = "hdf-org.yml"

// Manifest describes an organization pack.
type Manifest struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	// Marketplace is the pack's Claude Code marketplace file, relative to
	// the pack's root (default .claude-plugin/marketplace.json).
	Marketplace string `yaml:"marketplace"`
	// Adapters are folders of Go modules, relative to the pack's root; each
	// builds hdf-tracker-<folder name>.
	Adapters []string `yaml:"adapters"`
}

// Record is what an installed pack put on this machine.
type Record struct {
	Source  string   `json:"source"`
	Commit  string   `json:"commit"`
	Plugins []string `json:"plugins"`
	// Kept are marketplace plugins another source stages already (the HDF
	// core and hdf-tools from make install).
	Kept     []string `json:"kept,omitempty"`
	Adapters []string `json:"adapters"`
}

// Systems the adapters are built for, besides this machine: the agent
// container's Linux.
var linuxSystems = []string{"linux-arm64", "linux-amd64"}

// DistBranch is the branch of a pack that holds its built adapters (hdf org
// dist, run by the pack's CI), so that a machine without Go installs them.
// Its layout: <adapter>/source holds the git tree of the adapter's folder it
// was built from; <adapter>/<os>-<arch>/hdf-tracker-<adapter> the binaries.
const DistBranch = "hdf-dist"

// distRef is where a clone keeps the fetched DistBranch.
const distRef = "refs/hdf/dist"

// DistSystems are the systems hdf org dist builds for: those hdf releases
// run on, and the agent container's Linux.
var DistSystems = []string{"darwin-arm64", "darwin-amd64", "linux-arm64", "linux-amd64"}

// Orgs installs packs into Dir (~/.config/hdf): clones in Dir/orgs/<name>,
// plugins in Dir/plugins, adapters in Dir/adapters/<os>-<arch>.
type Orgs struct {
	Dir string
	// Source is the hdf CLI's Go module folder: adapters build against it
	// (make install records it in Dir/source).
	Source string
	Out    io.Writer
}

func (o *Orgs) say(format string, a ...any) { fmt.Fprintf(o.Out, format+"\n", a...) }

func (o *Orgs) orgsDir() string               { return filepath.Join(o.Dir, "orgs") }
func (o *Orgs) clone(name string) string      { return filepath.Join(o.orgsDir(), name) }
func (o *Orgs) record(name string) string     { return filepath.Join(o.orgsDir(), name+".json") }
func (o *Orgs) plugins() string               { return filepath.Join(o.Dir, "plugins") }
func (o *Orgs) adapters(system string) string { return filepath.Join(o.Dir, "adapters", system) }

// run runs a command and returns its trimmed output; env adds variables.
func run(ctx context.Context, dir string, env []string, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	if dir != "" {
		// The inherited PWD names the caller's folder; go reads it.
		cmd.Env = append(cmd.Env, "PWD="+dir)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if i := strings.LastIndex(msg, "\n"); i >= 0 {
			msg = msg[i+1:]
		}
		return "", fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, msg)
	}
	return strings.TrimSpace(out.String()), nil
}

// ReadManifest reads hdf-org.yml in dir.
func ReadManifest(dir string) (Manifest, error) {
	var m Manifest
	b, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		return m, fmt.Errorf("%s: not an organization pack (no %s)", dir, ManifestFile)
	}
	if err := yaml.Unmarshal(b, &m); err != nil {
		return m, fmt.Errorf("%s: %w", ManifestFile, err)
	}
	if err := tracker.ValidName(m.Name); err != nil {
		return m, fmt.Errorf("%s: name: %w", ManifestFile, err)
	}
	if m.Marketplace == "" {
		m.Marketplace = ".claude-plugin/marketplace.json"
	}
	for _, p := range append([]string{m.Marketplace}, m.Adapters...) {
		if !inside(p) {
			return m, fmt.Errorf("%s: %q is outside the pack", ManifestFile, p)
		}
	}
	return m, nil
}

// inside reports whether a relative path stays inside its root.
func inside(p string) bool {
	c := filepath.Clean(p)
	return c != "." && !filepath.IsAbs(c) && c != ".." && !strings.HasPrefix(c, ".."+string(filepath.Separator))
}

// Add clones a pack from src (a git URL, owner/repo on GitHub, or a local
// git folder) and installs it.
func (o *Orgs) Add(ctx context.Context, src string) error {
	if err := os.MkdirAll(o.orgsDir(), 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(o.orgsDir(), ".add-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	url := gitURL(src)
	if _, err := run(ctx, "", nil, "git", "clone", "--quiet", "--", url, tmp); err != nil {
		return fmt.Errorf("clone %s (you need read access to it): %w", src, err)
	}
	m, err := ReadManifest(tmp)
	if err != nil {
		return err
	}
	if _, err := os.Stat(o.clone(m.Name)); err == nil {
		return fmt.Errorf("the organization %s is already added: hdf org update %s", m.Name, m.Name)
	}
	if err := os.Rename(tmp, o.clone(m.Name)); err != nil {
		return err
	}
	if err := o.install(ctx, m.Name, url); err != nil {
		// Nothing of a pack that did not install stays: add can run again.
		r, _ := o.Read(m.Name)
		o.uninstall(r)
		_ = os.RemoveAll(o.clone(m.Name))
		_ = os.Remove(o.record(m.Name))
		return err
	}
	return nil
}

var ownerRepoRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// gitURL turns owner/repo into a GitHub URL; other sources stay as given.
func gitURL(src string) string {
	if ownerRepoRE.MatchString(src) {
		if _, err := os.Stat(src); err != nil {
			return "https://github.com/" + src + ".git"
		}
	}
	return src
}

// Update fetches the pack's new commits (fast-forward only) and installs it
// again.
func (o *Orgs) Update(ctx context.Context, name string) error {
	dir := o.clone(name)
	if _, err := os.Stat(dir); err != nil {
		return fmt.Errorf("no organization %s: hdf org list", name)
	}
	old, _ := run(ctx, dir, nil, "git", "rev-parse", "--short", "HEAD")
	if _, err := run(ctx, dir, nil, "git", "pull", "--quiet", "--ff-only"); err != nil {
		return err
	}
	cur, _ := run(ctx, dir, nil, "git", "rev-parse", "--short", "HEAD")
	if old == cur {
		o.say("%s: no new commits (%s)", name, cur)
	} else {
		o.say("%s: %s -> %s", name, old, cur)
	}
	src, _ := run(ctx, dir, nil, "git", "remote", "get-url", "origin")
	err := o.install(ctx, name, src)
	if err == nil || old == cur {
		return err
	}
	// The new commit did not install: go back to the one that did, so the
	// machine keeps its plugins and adapters.
	if _, rerr := run(ctx, dir, nil, "git", "reset", "--quiet", "--hard", old); rerr != nil {
		return fmt.Errorf("%w; going back to %s failed too: %v", err, old, rerr)
	}
	if rerr := o.install(ctx, name, src); rerr != nil {
		return fmt.Errorf("%w; installing %s again failed too: %v", err, old, rerr)
	}
	return fmt.Errorf("%w; %s stays installed", err, old)
}

// Sync installs every added pack again from its clone, without fetching:
// make install runs it after it replaces the plugins and adapters.
func (o *Orgs) Sync(ctx context.Context) error {
	names, err := o.Names()
	if err != nil {
		return err
	}
	for _, n := range names {
		src, _ := run(ctx, o.clone(n), nil, "git", "remote", "get-url", "origin")
		if err := o.install(ctx, n, src); err != nil {
			return fmt.Errorf("%s: %w", n, err)
		}
	}
	return nil
}

// Names lists the added packs.
func (o *Orgs) Names() ([]string, error) {
	entries, err := os.ReadDir(o.orgsDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// Read returns the record of an installed pack.
func (o *Orgs) Read(name string) (Record, error) {
	var r Record
	b, err := os.ReadFile(o.record(name))
	if err != nil {
		return r, err
	}
	return r, json.Unmarshal(b, &r)
}

// List prints the added packs.
func (o *Orgs) List() error {
	names, err := o.Names()
	if err != nil {
		return err
	}
	if len(names) == 0 {
		o.say("no organization added: hdf org add <git URL of your organization's pack>")
		return nil
	}
	for _, n := range names {
		r, err := o.Read(n)
		if err != nil {
			o.say("%s  (not installed: hdf org update %s)", n, n)
			continue
		}
		o.say("%s  %s  %s\n  plugins: %s\n  adapters: %s", n, r.Commit, r.Source, strings.Join(r.Plugins, ", "), strings.Join(r.Adapters, ", "))
	}
	return nil
}

// Remove takes a pack's plugins, adapters and clone off this machine.
func (o *Orgs) Remove(name string) error {
	if err := tracker.ValidName(name); err != nil {
		return err
	}
	if _, err := os.Stat(o.clone(name)); err != nil {
		return fmt.Errorf("no organization %s: hdf org list", name)
	}
	r, _ := o.Read(name)
	o.uninstall(r)
	if err := os.RemoveAll(o.clone(name)); err != nil {
		return err
	}
	_ = os.Remove(o.record(name))
	o.say("removed %s", name)
	return nil
}

func (o *Orgs) uninstall(r Record) {
	for _, p := range r.Plugins {
		_ = os.RemoveAll(filepath.Join(o.plugins(), p))
	}
	for _, sys := range o.systems() {
		for _, a := range r.Adapters {
			_ = os.Remove(filepath.Join(o.adapters(sys), tracker.AdapterFile(a)))
		}
	}
}

func (o *Orgs) systems() []string {
	return append([]string{runtime.GOOS + "-" + runtime.GOARCH}, linuxSystems...)
}

// owned lists the plugins and adapters other packs installed.
func (o *Orgs) owned(except string) (plugins, adapters []string) {
	names, _ := o.Names()
	for _, n := range names {
		if n == except {
			continue
		}
		if r, err := o.Read(n); err == nil {
			plugins = append(plugins, r.Plugins...)
			adapters = append(adapters, r.Adapters...)
		}
	}
	return plugins, adapters
}

// install stages the pack's plugins and builds its adapters, then writes its
// record. A plugin or adapter that another source already provides is kept
// as it is (plugins) or refused (adapters: one name, one tracker).
func (o *Orgs) install(ctx context.Context, name, source string) error {
	dir := o.clone(name)
	m, err := ReadManifest(dir)
	if err != nil {
		return err
	}
	if m.Name != name {
		return fmt.Errorf("%s: the pack is now named %s: hdf org remove %s, then hdf org add again", ManifestFile, m.Name, name)
	}
	commit, _ := run(ctx, dir, nil, "git", "rev-parse", "--short", "HEAD")
	old, _ := o.Read(name)
	o.uninstall(old)
	otherPlugins, otherAdapters := o.owned(name)

	rec := Record{Source: source, Commit: commit}
	entries, err := readMarketplace(filepath.Join(dir, m.Marketplace))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(o.plugins(), 0o755); err != nil {
		return err
	}
	for _, e := range entries {
		if err := tracker.ValidName(e.Name); err != nil {
			return fmt.Errorf("marketplace plugin %q: %w", e.Name, err)
		}
		dst := filepath.Join(o.plugins(), e.Name)
		if _, err := os.Stat(dst); err == nil {
			if slices.Contains(otherPlugins, e.Name) {
				return fmt.Errorf("plugin %s comes from another organization already", e.Name)
			}
			rec.Kept = append(rec.Kept, e.Name)
			continue
		}
		if err := stage(ctx, filepath.Dir(filepath.Dir(filepath.Join(dir, m.Marketplace))), e, dst); err != nil {
			return fmt.Errorf("plugin %s: %w", e.Name, err)
		}
		rec.Plugins = append(rec.Plugins, e.Name)
	}

	if len(m.Adapters) > 0 {
		// The pack's built adapters; offline, the copy of the last fetch.
		_, _ = run(ctx, dir, nil, "git", "fetch", "--quiet", "--depth", "1", "origin", "+refs/heads/"+DistBranch+":"+distRef)
	}
	for _, a := range m.Adapters {
		an := filepath.Base(filepath.Clean(a))
		if err := tracker.ValidName(an); err != nil {
			return fmt.Errorf("adapter %s: %w", a, err)
		}
		host := filepath.Join(o.adapters(o.systems()[0]), tracker.AdapterFile(an))
		if _, err := os.Stat(host); err == nil || slices.Contains(otherAdapters, an) {
			return fmt.Errorf("adapter %s: hdf or another organization brings an adapter with this name", an)
		}
		built, why := o.prebuilt(ctx, dir, a, an)
		if !built {
			if err := o.build(ctx, filepath.Join(dir, a), an, o.systems(), func(sys string) string {
				return filepath.Join(o.adapters(sys), tracker.AdapterFile(an))
			}); err != nil {
				return fmt.Errorf("adapter %s: %s, and hdf cannot build it: %w", an, why, err)
			}
		}
		rec.Adapters = append(rec.Adapters, an)
	}
	b, _ := json.MarshalIndent(rec, "", "  ")
	if err := os.WriteFile(o.record(name), append(b, '\n'), 0o600); err != nil {
		return err
	}
	o.say("%s %s: plugins %s; adapters %s", name, commit, orNone(rec.Plugins), orNone(rec.Adapters))
	if len(rec.Kept) > 0 {
		o.say("  kept from make install: %s", strings.Join(rec.Kept, ", "))
	}
	return nil
}

func orNone(v []string) string {
	if len(v) == 0 {
		return "none"
	}
	return strings.Join(v, ", ")
}

// prebuilt installs an adapter from the pack's DistBranch when it was built
// from the adapter's folder as the clone has it. Else it says why not.
func (o *Orgs) prebuilt(ctx context.Context, dir, folder, name string) (bool, string) {
	want, err := run(ctx, dir, nil, "git", "rev-parse", "HEAD:"+filepath.ToSlash(filepath.Clean(folder)))
	if err != nil {
		return false, "its folder is not in the pack's last commit"
	}
	got, err := run(ctx, dir, nil, "git", "show", distRef+":"+name+"/source")
	if err != nil {
		return false, "the pack has no built adapters (branch " + DistBranch + ")"
	}
	if got != want {
		return false, "the pack's built adapter (branch " + DistBranch + ") is for other code"
	}
	for _, sys := range o.systems() {
		out := filepath.Join(o.adapters(sys), tracker.AdapterFile(name))
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return false, err.Error()
		}
		f, err := os.OpenFile(out, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			return false, err.Error()
		}
		cmd := exec.CommandContext(ctx, "git", "cat-file", "blob", distRef+":"+name+"/"+sys+"/"+tracker.AdapterFile(name))
		cmd.Dir, cmd.Stdout = dir, f
		err = cmd.Run()
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(out)
			return false, "the pack's built adapters (branch " + DistBranch + ") have no " + sys
		}
	}
	o.say("  %s: built adapter from the pack's %s branch", name, DistBranch)
	return true, ""
}

// Dist builds the adapters of the pack in packDir into out, in the layout
// of DistBranch. The pack's CI publishes out as that branch.
func (o *Orgs) Dist(ctx context.Context, packDir, out string) error {
	// The go.work that builds an adapter is in a temporary folder: relative
	// paths would point there.
	packDir, err := filepath.Abs(packDir)
	if err != nil {
		return err
	}
	if out, err = filepath.Abs(out); err != nil {
		return err
	}
	m, err := ReadManifest(packDir)
	if err != nil {
		return err
	}
	for _, a := range m.Adapters {
		an := filepath.Base(filepath.Clean(a))
		if err := tracker.ValidName(an); err != nil {
			return fmt.Errorf("adapter %s: %w", a, err)
		}
		if dirty, _ := run(ctx, packDir, nil, "git", "status", "--porcelain", "--", a); dirty != "" {
			return fmt.Errorf("adapter %s: its folder has changes that are not committed", an)
		}
		tree, err := run(ctx, packDir, nil, "git", "rev-parse", "HEAD:"+filepath.ToSlash(filepath.Clean(a)))
		if err != nil {
			return fmt.Errorf("adapter %s: %w", an, err)
		}
		if err := o.build(ctx, filepath.Join(packDir, a), an, DistSystems, func(sys string) string {
			return filepath.Join(out, an, sys, tracker.AdapterFile(an))
		}); err != nil {
			return fmt.Errorf("adapter %s: %w", an, err)
		}
		if err := os.WriteFile(filepath.Join(out, an, "source"), []byte(tree+"\n"), 0o644); err != nil {
			return err
		}
		o.say("%s: %s (%s)", an, strings.Join(DistSystems, ", "), tree[:12])
	}
	return nil
}

// build compiles one adapter for systems into outFor(system), against the
// hdf CLI's own module (a go.work, so the pack needs no fixed version of it).
func (o *Orgs) build(ctx context.Context, moddir, name string, systems []string, outFor func(string) string) error {
	moddir, err := filepath.Abs(moddir)
	if err != nil {
		return err
	}
	if o.Source == "" {
		return errors.New("Go and the hdf source are not installed (make install in the cli folder of the hdf repository)")
	}
	if _, err := os.Stat(filepath.Join(o.Source, "go.mod")); err != nil {
		return fmt.Errorf("the hdf CLI's source %s is gone: run make install in the cli folder of the hdf repository", o.Source)
	}
	work, err := os.MkdirTemp("", "hdf-org-work-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	gowork := filepath.Join(work, "go.work")
	// GOWORK=off: a go.work above the source (a pack under development)
	// would list its modules too.
	goVersion, err := run(ctx, o.Source, []string{"GOWORK=off"}, "go", "list", "-m", "-f", "{{.GoVersion}}")
	if err != nil {
		return err
	}
	if err := os.WriteFile(gowork, []byte(fmt.Sprintf("go %s\n\nuse (\n\t%q\n\t%q\n)\n", goVersion, moddir, o.Source)), 0o600); err != nil {
		return err
	}
	for _, sys := range systems {
		goos, goarch, _ := strings.Cut(sys, "-")
		out := outFor(sys)
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		env := []string{"GOWORK=" + gowork, "GOOS=" + goos, "GOARCH=" + goarch, "CGO_ENABLED=0"}
		if _, err := run(ctx, moddir, env, "go", "build", "-trimpath", "-ldflags", "-s -w", "-o", out, "."); err != nil {
			return fmt.Errorf("adapter %s for %s: %w", name, sys, err)
		}
	}
	return nil
}

// entry is one plugin of a marketplace. Source is a relative path ("./x")
// or an object for a remote source.
type entry struct {
	Name   string          `json:"name"`
	Source json.RawMessage `json:"source"`
}

func readMarketplace(path string) ([]entry, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("the pack's marketplace: %w", err)
	}
	var m struct {
		Plugins []entry `json:"plugins"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return m.Plugins, nil
}

// stage copies a plugin with a relative source from the pack's root to dst.
// A remote source (the HDF core, hdf-tools) must be staged already by make
// install in the hdf repository.
func stage(ctx context.Context, root string, e entry, dst string) error {
	var rel string
	if err := json.Unmarshal(e.Source, &rel); err != nil {
		return errors.New("its source is remote and it is not staged: run make install in the cli folder of the hdf repository")
	}
	if !strings.HasPrefix(rel, "./") || !inside(rel) {
		return fmt.Errorf("source %q must be a path inside the pack that starts with ./", rel)
	}
	src := filepath.Join(root, filepath.Clean(rel))
	if _, err := os.Stat(filepath.Join(src, ".claude-plugin", "plugin.json")); err != nil {
		return fmt.Errorf("%s has no .claude-plugin/plugin.json", rel)
	}
	tmp := dst + ".tmp"
	_ = os.RemoveAll(tmp)
	if _, err := run(ctx, "", nil, "cp", "-R", src, tmp); err != nil {
		return err
	}
	if _, err := run(ctx, "", nil, "chmod", "-R", "a+rX", tmp); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}
