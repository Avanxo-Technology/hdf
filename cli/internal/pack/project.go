// Package pack sets up the agent environment of a project (hdf project): the
// agent container that hdf generates in .devcontainer/, joined to the
// services and tools the project declares in hdf/agent/.
package pack

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/template"

	"github.com/Avanxo-Technology/hdf/cli/internal/agentenv"
	"github.com/Avanxo-Technology/hdf/cli/internal/config"
	"github.com/Avanxo-Technology/hdf/cli/internal/engine"
	"github.com/Avanxo-Technology/hdf/cli/internal/sys"
	"github.com/Avanxo-Technology/hdf/cli/tracker"
)

//go:embed all:agent
var agentFS embed.FS

// Project sets up, checks and removes the agent environment of projects.
type Project struct {
	R   sys.Runner
	Out io.Writer
	// Arch of the container engine's machine (arm64 or amd64); empty asks
	// the engine.
	Arch string
	// Engine runs the containers; the zero value is engine.Default.
	// EngineFrom says where hdf took it from; EngineErr why it has none
	// (commands that need the engine return it).
	Engine     engine.Engine
	EngineFrom engine.Source
	EngineErr  error
	// Ask reads an answer from the person at the terminal; secret hides it.
	// nil means no terminal: init takes defaults and asks nothing.
	Ask func(prompt string, secret bool) (string, error)
}

// InitOptions are the flags of `hdf project init`.
type InitOptions struct {
	Dir      string
	Name     string
	MoveEnv  bool
	NoBranch bool
	AppPort  int
	// AgentAuth is the isolation.agent_auth to record in the project profile
	// when it has none; empty asks at the terminal, or takes the organization's.
	AgentAuth string
	// Rename moves a checkout set up under another name to Name (or the
	// profile's meta.name), copying the agent's keys.
	Rename bool
}

// tmplData feeds the templates.
type tmplData struct {
	Name string
	Spec AgentSpec
	// Forge names the forge; ForgeImage is its Dockerfile steps.
	Forge, ForgeImage string
}

func (g *Project) say(format string, a ...any) { fmt.Fprintf(g.Out, format+"\n", a...) }

func (g *Project) git(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := g.R.Run(ctx, nil, "git", append([]string{"-C", dir}, args...)...)
	return strings.TrimSpace(out), err
}

// envDir keeps developers' .env files moved out of their checkouts.
func envDir() string { return filepath.Join(config.Dir(), "env") }

// Init sets up the agent environment of the project in o.Dir.
func (g *Project) Init(ctx context.Context, o InitOptions) error {
	dir, err := filepath.Abs(o.Dir)
	if err != nil {
		return err
	}
	if _, err := g.git(ctx, dir, "rev-parse", "--git-dir"); err != nil {
		return fmt.Errorf("%s is not a git repository", dir)
	}
	spec, err := ReadAgentSpec(dir)
	if err != nil {
		return err
	}
	name, oldName, err := initName(dir, o)
	if err != nil {
		return err
	}

	if oldName != "" {
		if e, err := agentenv.Load(oldName); err != nil {
			return err
		} else if e != nil {
			return fmt.Errorf("the agent environment %s still exists: run hdf agent down before the rename", e.ID)
		}
	}

	// Prerequisites, checked before anything changes: the Linux binary of
	// hdf and the HDF plugins for the agent's Claude, both mounted read-only
	// in the container.
	bin, arch, err := g.linuxBinary(ctx)
	if err != nil {
		return err
	}
	plugins := filepath.Join(config.Dir(), "plugins")
	for _, p := range []string{"hdf", "hdf-tools"} {
		if _, err := os.Stat(filepath.Join(plugins, p, ".claude-plugin", "plugin.json")); err != nil {
			return fmt.Errorf("HDF plugin %s missing in %s: install hdf again (install.sh or make install)", p, plugins)
		}
	}

	// The profile decides the agent's workspace, the role of the host's Claude
	// sessions and how the agent signs in to Claude. A profile that cannot be
	// read leaves the defaults; Check reports it.
	setup, err := config.LoadSetup(dir)
	profileOK := err == nil
	if !profileOK {
		setup = config.Setup{AgentWorkspace: config.WorkspaceCheckout, AgentAuth: config.AuthAPIKey, AgentName: "HDF Agent"}
	} else if o.AgentAuth != "" && setup.ProjectAgentAuth && o.AgentAuth != setup.AgentAuth {
		return fmt.Errorf("hdf/profile.yml sets isolation.agent_auth: %s; change it there to use %s", setup.AgentAuth, o.AgentAuth)
	}
	// The tracker's adapter, for this machine (hdf task) and for the agent's
	// Linux container: it names the tracker's token and hosts.
	adapters := filepath.Join(config.Dir(), "adapters", "linux-"+arch)
	var desc tracker.Description
	if profileOK {
		if desc, err = describeTracker(setup); err != nil {
			return err
		}
		if _, err := tracker.Lookup(adapters, setup.Tracker); err != nil {
			return err
		}
	}
	// The forge (repository.forge): its token, hosts and image steps. Without
	// a profile, init renders the default forge's and check reports the rest.
	forgeName := setup.Forge
	if forgeName == "" {
		forgeName = "github"
	}
	forge, err := forgeOf(forgeName)
	if err != nil {
		return err
	}

	// 1. Secrets of the developer's stack must not be visible to the agent.
	if err := g.handleEnv(dir, name, o.MoveEnv); err != nil {
		return err
	}
	// 2. Work branch.
	if !o.NoBranch {
		if err := g.branch(ctx, dir); err != nil {
			return err
		}
	}
	// The choice of Claude access goes into the project profile on the work
	// branch, once the steps that can refuse are past.
	if profileOK {
		if err := g.recordAgentAuth(dir, &setup, o.AgentAuth); err != nil {
			return err
		}
	}
	// 3. The agent's keys, outside the repository.
	pdir := config.ProjectDir(name)
	agent, err := config.ReadEnv(filepath.Join(pdir, "agent.env"))
	if err != nil {
		return err
	}
	if len(agent.Header) == 0 {
		agent.Header = []string{
			"# Agent credentials of " + name + " (hdf): read only by the agent container.",
			"# Add or change the agent's keys with: hdf project keys",
		}
	}
	for _, k := range agentKeys(setup.AgentAuth, forge.TokenEnv, desc.TokenEnv) {
		agent.Keep(k)
	}
	// Commits made by the agent carry its own name, apart from the people's
	// (repository.agent_author).
	email := setup.AgentEmail
	if email == "" {
		email = "hdf-agent@localhost"
	}
	for _, k := range []string{"GIT_AUTHOR", "GIT_COMMITTER"} {
		agent.Default(k+"_NAME", setup.AgentName)
		agent.Default(k+"_EMAIL", email)
	}
	if oldName != "" {
		if err := copyAgentKeys(oldName, agent, keyAPI, keyOAuth, forge.TokenEnv, desc.TokenEnv); err != nil {
			return err
		}
	}
	if err := agent.Write(filepath.Join(pdir, "agent.env")); err != nil {
		return err
	}
	g.say("keys of the agent: %s (mode 0600)", filepath.Join(pdir, "agent.env"))

	// 4. The app's port on this machine.
	app := 0
	if spec.Port > 0 {
		if app, err = g.port(name, o.AppPort); err != nil {
			return err
		}
	}

	// 5. The role of the host's Claude sessions, as the profile asks
	// (isolation.host_role).
	if setup.HostRole != "" && setup.AgentWorkspace == config.WorkspaceOwnClone {
		if err := setHostRole(dir, setup.HostRole); err != nil {
			return err
		}
		g.say("host: Claude sessions in this checkout run as %s (%s)", setup.HostRole, hostSettings)
	}

	// 6. Files in the repository.
	// A profile that does not read leaves the list empty: the check at the
	// end reports the profile.
	hosts, _ := config.LoadHosts(dir)
	files, base, err := renderAgent(name, forgeName, spec, hosts)
	if err != nil {
		return err
	}
	if err := g.write(dir, files); err != nil {
		return err
	}
	if err := g.dropDevcontainer(dir); err != nil {
		return err
	}
	local := &config.EnvFile{Values: map[string]string{}, Header: []string{"# Written by hdf for this machine. Not committed."}}
	local.Set("HDF_PROJECT", name)
	if app > 0 {
		local.Set("HDF_APP_PORT", strconv.Itoa(app))
	}
	local.Set("HDF_AGENT_BASE", base)
	local.Set("HDF_AGENT_ENV", filepath.Join(pdir, "agent.env"))
	local.Set("HDF_BIN", bin)
	local.Set("HDF_PLUGINS", plugins)
	local.Set("HDF_ADAPTERS", adapters)
	local.Set("HDF_TRACKER_HOSTS", trackerHosts(desc))
	local.Set("HDF_FORGE_HOSTS", forgeHosts(forge))
	local.Set("HDF_QA_ORIGIN", setup.QAOrigin)
	if err := local.Write(filepath.Join(dir, ".devcontainer", ".env")); err != nil {
		return err
	}
	if err := ensureIgnored(dir, ".devcontainer/.env", ".hdf/", hostSettings); err != nil {
		return err
	}
	// The container engine would create the shared .hdf folder as root on Linux.
	if err := os.MkdirAll(filepath.Join(dir, ".hdf"), 0o755); err != nil {
		return err
	}

	g.say("")
	if app > 0 {
		g.say("  the agent's app: http://localhost:%d", app)
	}
	if _, err := os.Stat(filepath.Join(dir, agentSeed)); err == nil {
		g.say("  optional test data: hdf project seed")
	}
	g.say("  review and commit the .devcontainer/ files on this branch")
	if oldName != "" {
		g.say("")
		g.say("  renamed from %s: the agent stack, port and Claude login of %s stay until you run:", oldName, oldName)
		g.say("    hdf project remove --name %s --dir %s", oldName, dir)
	}
	// 7. Init succeeds only when the agent can start (hdf project check). At a
	// terminal it first asks for the agent's keys that are still empty.
	err = Check(dir)
	var nr *NotReady
	if errors.As(err, &nr) && g.Ask != nil {
		g.say("")
		if added, kerr := g.askKeys(filepath.Join(pdir, "agent.env"), setup, false); kerr != nil {
			return kerr
		} else if added {
			err = Check(dir)
		}
	}
	if err != nil {
		return err
	}
	g.say("Agent environment ready for %s. Start it: hdf agent up", name)
	return nil
}

// initName decides the project name for init: the flag, else meta.name of
// the project profile, else the name the checkout is set up with, else the
// folder. A checkout set up under another name stops init unless Rename: a
// new name means a new agent stack, new database users and a new Claude
// login. It returns the old name when renaming.
func initName(dir string, o InitOptions) (name, oldName string, err error) {
	cur := setupName(dir)
	name = o.Name
	if name == "" {
		name = profileName(dir)
	}
	if name == "" {
		name = cur
	}
	if name == "" {
		name = strings.ToLower(filepath.Base(dir))
	}
	if err := config.ValidName(name); err != nil {
		return "", "", err
	}
	if cur == "" || cur == name {
		return name, "", nil
	}
	if !o.Rename {
		return "", "", fmt.Errorf("this checkout is set up as %s, and the name is now %s (--name or meta.name in hdf/profile.yml). "+
			"A new name makes a new agent stack: new volumes, a new port and a new Claude login (the login in the old volume stays behind). "+
			"Run again with --rename to move to %s (the agent's keys are copied), or with --name %s to keep the old name", cur, name, name, cur)
	}
	return name, cur, nil
}

// copyAgentKeys fills the agent's empty keys with those of the old name.
func copyAgentKeys(oldName string, agent *config.EnvFile, keys ...string) error {
	old, err := config.ReadEnv(filepath.Join(config.ProjectDir(oldName), "agent.env"))
	if err != nil {
		return err
	}
	for _, k := range keys {
		if k == "" {
			continue
		}
		if v := old.Values[k]; strings.TrimSpace(v) != "" && strings.TrimSpace(agent.Values[k]) == "" {
			agent.Set(k, v)
		}
	}
	return nil
}

// recordAgentAuth writes isolation.agent_auth into the project profile when
// the project has none: the flag, else the person's answer, else the
// organization's value. A flag that differs from the project's value stops.
func (g *Project) recordAgentAuth(dir string, setup *config.Setup, flag string) error {
	if setup.ProjectAgentAuth {
		return nil
	}
	auth := flag
	if auth == "" {
		auth = setup.AgentAuth
		if g.Ask != nil {
			g.say("How does this project's agent sign in to Claude (isolation.agent_auth)?")
			g.say("  %-8s a Claude subscription: a token from `claude setup-token`, or a login in the agent's container", config.AuthSession)
			g.say("  %-8s an Anthropic Console key of the client's workspace (billed per use)", config.AuthAPIKey)
			for {
				a, err := g.Ask(fmt.Sprintf("agent_auth [%s]: ", setup.AgentAuth), false)
				if err != nil {
					return err
				}
				a = strings.TrimSpace(a)
				if a == "" || a == config.AuthSession || a == config.AuthAPIKey {
					if a != "" {
						auth = a
					}
					break
				}
				g.say("  answer %s or %s", config.AuthSession, config.AuthAPIKey)
			}
		}
	}
	if err := config.RecordAgentAuth(dir, auth); err != nil {
		return err
	}
	setup.AgentAuth, setup.ProjectAgentAuth = auth, true
	g.say("profile: isolation.agent_auth: %s recorded in hdf/profile.yml (commit it with the .devcontainer/ files)", auth)
	return nil
}

func (g *Project) handleEnv(dir, name string, move bool) error {
	envPath := filepath.Join(dir, ".env")
	fi, err := os.Lstat(envPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		target, _ := os.Readlink(envPath)
		if !filepath.IsAbs(target) || strings.HasPrefix(target, dir) {
			return fmt.Errorf(".env links to %s, inside the project: the agent would read it", target)
		}
		g.say(".env: already outside the project (%s)", target)
		return nil
	}
	if !move {
		return fmt.Errorf(".env is in the project folder, so the agent would read it. Run again with --move-env: it moves .env to %s and leaves a link that only this machine can follow", envDir())
	}
	dst := filepath.Join(envDir(), name+".env")
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("%s exists already: move it away or link .env to it yourself", dst)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	if err := os.Rename(envPath, dst); err != nil {
		return err
	}
	if err := os.Chmod(dst, 0o600); err != nil {
		return err
	}
	if err := os.Symlink(dst, envPath); err != nil {
		_ = os.Rename(dst, envPath)
		return err
	}
	g.say(".env: moved to %s; .env is now a link to it (inside the container the link leads nowhere)", dst)
	return nil
}

func (g *Project) branch(ctx context.Context, dir string) error {
	cur, err := g.git(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return err
	}
	if cur != "main" && cur != "development" {
		g.say("branch: %s", cur)
		return nil
	}
	const work = "feature/hdf-agent"
	if _, err := g.git(ctx, dir, "rev-parse", "--verify", "--quiet", work); err == nil {
		if _, err := g.git(ctx, dir, "switch", work); err != nil {
			return err
		}
	} else if _, err := g.git(ctx, dir, "switch", "-c", work); err != nil {
		return err
	}
	g.say("branch: %s (from %s)", work, cur)
	return nil
}

// linuxBinary returns the hdf binary for the container engine's Linux and its
// architecture (arm64 or amd64).
func (g *Project) linuxBinary(ctx context.Context) (string, string, error) {
	arch := g.Arch
	if arch == "" {
		if g.EngineErr != nil {
			return "", "", g.EngineErr
		}
		e := g.Engine.Or()
		out, err := g.R.Run(ctx, nil, e.Bin, "info", "-f", e.ArchFormat)
		if err != nil {
			return "", "", err
		}
		switch strings.TrimSpace(out) {
		case "aarch64", "arm64":
			arch = "arm64"
		case "x86_64", "amd64":
			arch = "amd64"
		default:
			return "", "", fmt.Errorf("unsupported %s architecture %q", e.Label, strings.TrimSpace(out))
		}
	}
	bin := filepath.Join(config.Dir(), "bin", "hdf-linux-"+arch)
	if _, err := os.Stat(bin); err != nil {
		return "", "", fmt.Errorf("%s is missing: install hdf again (install.sh or make install)", bin)
	}
	return bin, arch, nil
}

// port picks a free port for the project's app and remembers it in
// ports.env.
func (g *Project) port(name string, want int) (int, error) {
	file := filepath.Join(config.ProjectDir(name), "ports.env")
	saved, err := config.ReadEnv(file)
	if err != nil {
		return 0, err
	}
	taken := map[int]bool{}
	others, _ := filepath.Glob(filepath.Join(config.Dir(), "projects", "*", "ports.env"))
	for _, f := range others {
		if filepath.Dir(f) == config.ProjectDir(name) {
			continue
		}
		if e, err := config.ReadEnv(f); err == nil {
			if n, err := strconv.Atoi(e.Values["HDF_APP_PORT"]); err == nil {
				taken[n] = true
			}
		}
	}
	app := want
	if app == 0 {
		if a, _ := strconv.Atoi(saved.Values["HDF_APP_PORT"]); a > 0 && !taken[a] {
			app = a // keep: the stack may be running on it
		}
	}
	if app == 0 {
		for p := 8014; p < 8114; p++ {
			if !taken[p] && free(p) {
				app = p
				break
			}
		}
		if app == 0 {
			return 0, errors.New("no free port between 8014 and 8113: pass --app-port")
		}
	} else if taken[app] {
		return 0, fmt.Errorf("port %d is used by another hdf project", app)
	}
	saved.Set("HDF_APP_PORT", strconv.Itoa(app))
	return app, saved.Write(file)
}

func free(port int) bool {
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

// renderAgent renders the files hdf owns in .devcontainer/ (paths relative
// to it) and returns them with the tag of the base image they build.
func renderAgent(name, forgeName string, spec AgentSpec, hosts config.Hosts) (map[string][]byte, string, error) {
	forge, err := forgeOf(forgeName)
	if err != nil {
		return nil, "", err
	}
	data := tmplData{Name: name, Spec: spec, Forge: forgeName, ForgeImage: forge.Image}
	funcs := template.FuncMap{
		"join":  strings.Join,
		"quote": func(s string) string { b, _ := json.Marshal(s); return string(b) },
	}
	files := map[string][]byte{}
	err = fs.WalkDir(agentFS, "agent", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := agentFS.ReadFile(path)
		if err != nil {
			return err
		}
		t, err := template.New(path).Funcs(funcs).Option("missingkey=error").Parse(string(raw))
		if err != nil {
			return err
		}
		var b bytes.Buffer
		if err := t.Execute(&b, data); err != nil {
			return err
		}
		files[strings.TrimPrefix(path, "agent/")] = b.Bytes()
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	files[allowlistFile] = allowlistText(hosts)
	// The base image's tag follows its files: a change builds a new image.
	h := sha256.New()
	var names []string
	for rel := range files {
		if strings.HasPrefix(rel, "base/") {
			names = append(names, rel)
		}
	}
	sort.Strings(names)
	for _, rel := range names {
		fmt.Fprintf(h, "%s\x00%d\x00", rel, len(files[rel]))
		h.Write(files[rel])
	}
	return files, "hdf-agent-base:" + forgeName + "-" + hex.EncodeToString(h.Sum(nil))[:12], nil
}

// write puts the rendered files into .devcontainer/. They are hdf's: a
// person changes hdf/agent/ instead, and init writes them again.
// dropDevcontainer removes the devcontainer.json that earlier versions of hdf
// generated: an editor that opens it starts a container outside the
// environments hdf creates, limits and destroys. A file the project wrote stays.
func (g *Project) dropDevcontainer(dir string) error {
	path := filepath.Join(dir, ".devcontainer", "devcontainer.json")
	b, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(b, []byte(`"initializeCommand": "hdf agent base --dir ."`)) {
		return nil
	}
	g.say("  removed    .devcontainer/devcontainer.json (start the agent with hdf agent up, then attach the editor to its container)")
	return os.Remove(path)
}

func (g *Project) write(dir string, files map[string][]byte) error {
	var rels []string
	for rel := range files {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	for _, rel := range rels {
		dst := filepath.Join(dir, ".devcontainer", rel)
		mode := os.FileMode(0o644)
		if strings.HasSuffix(rel, "hdf-entrypoint.sh") || strings.HasSuffix(rel, "hdf-claude") {
			mode = 0o755
		}
		cur, err := os.ReadFile(dst)
		switch {
		case err == nil && bytes.Equal(cur, files[rel]):
			g.say("  unchanged  .devcontainer/%s", rel)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		verb := "created"
		if err == nil {
			verb = "replaced"
		}
		if err := os.WriteFile(dst, files[rel], mode); err != nil {
			return err
		}
		if err := os.Chmod(dst, mode); err != nil {
			return err
		}
		g.say("  %-10s .devcontainer/%s", verb, rel)
	}
	return nil
}

// ensureIgnored adds patterns to .gitignore when git does not ignore them yet.
func ensureIgnored(dir string, patterns ...string) error {
	gi := filepath.Join(dir, ".gitignore")
	cur, _ := os.ReadFile(gi)
	var add []string
	for _, p := range patterns {
		probe := strings.TrimSuffix(p, "/")
		if strings.HasSuffix(p, "/") {
			probe += "/x"
		}
		cmd := exec.Command("git", "-C", dir, "check-ignore", "-q", probe)
		if cmd.Run() == nil {
			continue
		}
		add = append(add, p)
	}
	if len(add) == 0 {
		return nil
	}
	text := string(cur)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	text += "# hdf agent environment (per machine)\n" + strings.Join(add, "\n") + "\n"
	return os.WriteFile(gi, []byte(text), 0o644)
}

// RemoveOptions are the flags of `hdf project remove`.
type RemoveOptions struct {
	Dir        string
	Name       string
	DropData   bool
	RestoreEnv bool
	// DropWork removes the agent's own clone even with work that is not pushed.
	DropWork bool
}

// Remove takes the project's agent environment off this machine.
func (g *Project) Remove(ctx context.Context, o RemoveOptions) error {
	dir, err := filepath.Abs(o.Dir)
	if err != nil {
		return err
	}
	name, err := ProjectName(dir, o.Name)
	if err != nil {
		return err
	}
	// Another name than the checkout's own (an old one after --rename) takes
	// out only that stack; the checkout's files belong to its current name.
	own := setupName(dir) == "" || setupName(dir) == name
	pdir := config.ProjectDir(name)
	if _, err := os.Stat(pdir); err != nil {
		return fmt.Errorf("%s is not set up (no %s)", name, pdir)
	}
	if e, err := agentenv.Load(name); err != nil {
		return err
	} else if e != nil {
		return fmt.Errorf("the agent environment %s still exists: run hdf agent down first", e.ID)
	}
	if found := g.unsavedWork(ctx, workspaceDir(name)); found != "" && !o.DropWork {
		return fmt.Errorf("the agent's workspace %s has %s: push or copy them, or run again with --drop-work", workspaceDir(name), found)
	}
	if g.EngineErr != nil {
		return g.EngineErr
	}
	e := g.Engine.Or()
	down := []string{"-p", "hdf-" + name, "down", "--remove-orphans"}
	if o.DropData {
		down = append(down, "--volumes")
	}
	if _, err := g.R.Run(ctx, nil, e.Bin, e.ComposeArgs(down...)...); err != nil {
		return err
	}
	if o.DropData {
		if _, err := g.R.Run(ctx, nil, e.Bin, "volume", "rm", "--force", LoginVolume(name)); err != nil {
			return err
		}
		g.say("stopped the agent stack hdf-%s and removed its volumes (the services' data and the agent's Claude login)", name)
	} else {
		g.say("stopped the agent stack hdf-%s (its volumes stay; --drop-data removes them)", name)
	}
	if o.RestoreEnv && own {
		envPath := filepath.Join(dir, ".env")
		src := filepath.Join(envDir(), name+".env")
		if target, err := os.Readlink(envPath); err == nil && target == src {
			if err := os.Remove(envPath); err != nil {
				return err
			}
			if err := os.Rename(src, envPath); err != nil {
				return err
			}
			g.say(".env: moved back into the project")
		} else {
			g.say(".env: not a link to %s; left as it is", src)
		}
	}
	if err := os.RemoveAll(pdir); err != nil {
		return err
	}
	if !own {
		g.say("removed %s. This checkout stays set up as %s.", pdir, setupName(dir))
		return nil
	}
	_ = os.Remove(filepath.Join(dir, ".devcontainer", ".env"))
	if err := setHostRole(dir, ""); err != nil {
		return err
	}
	g.say("removed %s. The .devcontainer/ files in the repository stay.", pdir)
	return nil
}

// HasSeed reports whether the project in dir can load test data.
func HasSeed(dir string) bool {
	fi, err := os.Stat(filepath.Join(dir, agentSeed))
	return err == nil && fi.Mode()&0o111 != 0
}

// SeedOptions are the flags of `hdf project seed`.
type SeedOptions struct {
	Name string
	Dir  string
	// Args go to the project's seed script.
	Args []string
	// Env are the variables of the agent environment to load the data into
	// (COMPOSE_PROJECT_NAME and what the compose file requires).
	Env []string
}

// Seed runs the project's hdf/agent/seed on this machine, with the agent
// stack's names in its environment: HDF_PROJECT, HDF_COMPOSE_FILE (the
// stack's compose file), HDF_ENGINE (the engine's command) and
// HDF_WORKSPACE. The script loads the test data it knows how to load.
func (g *Project) Seed(ctx context.Context, o SeedOptions) error {
	dir, err := filepath.Abs(o.Dir)
	if err != nil {
		return err
	}
	name, err := ProjectName(dir, o.Name)
	if err != nil {
		return err
	}
	local, err := config.ReadEnv(filepath.Join(dir, ".devcontainer", ".env"))
	if err != nil {
		return err
	}
	if local.Values["HDF_PROJECT"] != name {
		return fmt.Errorf("%s is not set up in this checkout: run hdf project init first", name)
	}
	script := filepath.Join(dir, agentSeed)
	if !HasSeed(dir) {
		return fmt.Errorf("%s is missing or not executable: the project writes it (see docs/agent-files.md)", agentSeed)
	}
	cmd := exec.CommandContext(ctx, script, o.Args...)
	cmd.Dir = dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, g.Out, g.Out
	cmd.Env = append(os.Environ(),
		"HDF_PROJECT="+name,
		"HDF_COMPOSE_FILE="+filepath.Join(dir, ".devcontainer", "compose.yml"),
		"HDF_ENGINE="+g.Engine.Or().Bin)
	cmd.Env = append(cmd.Env, o.Env...)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", agentSeed, err)
	}
	return nil
}
