// Package pack holds the stack profiles of `hdf <pack> ...`. The gosite pack
// sets up the agent environment of a gosite project (Go + Cockpit + Mongo +
// Redis) on the shared agent infrastructure.
package pack

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"text/template"

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
	"github.com/Avanxo-Technology/hdf/cli/internal/engine"
	"github.com/Avanxo-Technology/hdf/cli/internal/infra"
	"github.com/Avanxo-Technology/hdf/cli/internal/sys"
	"github.com/Avanxo-Technology/hdf/cli/tracker"
)

//go:embed all:gosite
var gositeFS embed.FS

// Infra is what the pack needs from the shared infrastructure.
type Infra interface {
	Up(ctx context.Context) error
	Provision(ctx context.Context, p infra.Project) error
	Deprovision(ctx context.Context, p infra.Project, dropData bool) error
	Seed(ctx context.Context, p infra.Project, data string) (int, error)
	Export(ctx context.Context, container, db string) (string, error)
}

// Gosite is the gosite stack: Go sites with Cockpit, Mongo and Redis.
type Gosite struct {
	R     sys.Runner
	Infra Infra
	Names infra.Names
	Out   io.Writer
	// Home holds ~/.config/gosite (the developer's moved .env files).
	Home string
	// Arch of the container engine's machine (arm64 or amd64); empty asks
	// the engine.
	Arch string
	// Engine runs the containers; the zero value is engine.Default.
	Engine engine.Engine
	// Ask reads an answer from the person at the terminal; secret hides it.
	// nil means no terminal: init takes defaults and asks nothing.
	Ask func(prompt string, secret bool) (string, error)
}

// InitOptions are the flags of `hdf project init`.
type InitOptions struct {
	Dir       string
	Name      string
	KeyPrefix string
	MoveEnv   bool
	Force     bool
	NoBranch  bool
	AppPort   int
	CMSPort   int
	// AgentAuth is the isolation.agent_auth to record in the project profile
	// when it has none; empty asks at the terminal, or takes the organization's.
	AgentAuth string
	// Rename moves a checkout set up under another name to Name (or the
	// profile's meta.name), copying the agent's keys.
	Rename bool
}

// tmplData feeds the templates.
type tmplData struct {
	Name, GoVersion, Network, MongoHost, RedisHost string
	// Forge names the forge; ForgeImage is its Dockerfile steps.
	Forge, ForgeImage string
}

func (g *Gosite) say(format string, a ...any) { fmt.Fprintf(g.Out, format+"\n", a...) }

func (g *Gosite) git(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := g.R.Run(ctx, nil, "git", append([]string{"-C", dir}, args...)...)
	return strings.TrimSpace(out), err
}

// project derives names and credentials of a project, keeping existing ones.
// keys are the agent's keys to list in agent.env, empty until a person adds
// them (hdf project keys).
func (g *Gosite) project(name, keyPrefix string, keys []string) (infra.Project, *config.EnvFile, *config.EnvFile, error) {
	dir := config.ProjectDir(name)
	stack, err := config.ReadEnv(filepath.Join(dir, "stack.env"))
	if err != nil {
		return infra.Project{}, nil, nil, err
	}
	agent, err := config.ReadEnv(filepath.Join(dir, "agent.env"))
	if err != nil {
		return infra.Project{}, nil, nil, err
	}
	if len(stack.Header) == 0 {
		stack.Header = []string{"# Agent stack of " + name + " (hdf): read by the agent and its CMS. Local test values."}
	}
	if len(agent.Header) == 0 {
		agent.Header = []string{
			"# Agent credentials of " + name + " (hdf): read only by the agent container.",
			"# Add or change the agent's keys with: hdf project keys",
		}
	}
	p := infra.Project{
		Name:          name,
		DB:            stack.Default("MONGO_DB", name),
		KeyPrefix:     keyPrefix,
		MongoUser:     stack.Default("MONGO_USER", name+"-agent"),
		MongoPassword: stack.Default("MONGO_PASSWORD", config.Secret(24)),
		RedisUser:     agent.Default("HDF_REDIS_USER", name+"-agent"),
		RedisPassword: agent.Default("HDF_REDIS_PASSWORD", config.Secret(24)),
	}
	if p.KeyPrefix == "" {
		p.KeyPrefix = agent.Default("HDF_REDIS_KEY_PREFIX", name+":")
	} else {
		agent.Set("HDF_REDIS_KEY_PREFIX", p.KeyPrefix)
	}
	stack.Set("MONGO_HOST", g.Names.Mongo)
	stack.Set("MONGO_PORT", "27017")
	stack.Default("COCKPIT_SEC_KEY", config.Secret(24))
	stack.Default("COCKPIT_API_TOKEN", config.Secret(24))
	// development turns the page cache off: the agent compares versions on
	// several local ports, and a shared cache key would serve the same page
	// to all of them (and a stale page after each change).
	agent.Set("APP_ENV", "development")
	agent.Set("REDIS_URL", fmt.Sprintf("redis://%s:%s@%s:6379/0", p.RedisUser, p.RedisPassword, g.Names.Redis))
	for _, k := range keys {
		agent.Keep(k)
	}
	return p, stack, agent, nil
}

// Init sets up the agent environment of a gosite project.
// Detect recognizes a gosite project by its files.
func (g *Gosite) Detect(dir string) error {
	for _, f := range []string{"docker-compose.yml", "go.mod", "cockpit/config.php", "deploy/Dockerfile.cms"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			return fmt.Errorf("%s is missing", f)
		}
	}
	return nil
}

// Check reports what keeps the project's agent from starting.
func (g *Gosite) Check(dir string) error { return Check(dir) }

func (g *Gosite) Init(ctx context.Context, o InitOptions) error {
	dir, err := filepath.Abs(o.Dir)
	if err != nil {
		return err
	}
	if err := g.Detect(dir); err != nil {
		return fmt.Errorf("%s does not look like a gosite project: %w", dir, err)
	}
	name, oldName, err := initName(dir, o)
	if err != nil {
		return err
	}
	if _, err := g.git(ctx, dir, "rev-parse", "--git-dir"); err != nil {
		return fmt.Errorf("%s is not a git repository", dir)
	}
	keyPrefix := o.KeyPrefix
	if keyPrefix == "" {
		keyPrefix = detectKeyPrefix(dir)
	}

	// Prerequisites, checked before anything changes: the Linux binary of
	// hdf and the HDF plugins for the agent's Claude (make install), both
	// mounted read-only in the container.
	bin, arch, err := g.linuxBinary(ctx)
	if err != nil {
		return err
	}
	plugins := filepath.Join(config.Dir(), "plugins")
	for _, p := range []string{"hdf", "hdf-tools"} {
		if _, err := os.Stat(filepath.Join(plugins, p, ".claude-plugin", "plugin.json")); err != nil {
			return fmt.Errorf("HDF plugin %s missing in %s: run make install in hdf/cli", p, plugins)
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
	// 3. Shared infrastructure and this project's users.
	if err := g.Infra.Up(ctx); err != nil {
		return err
	}
	p, stack, agent, err := g.project(name, keyPrefix, agentKeys(setup.AgentAuth, forge.TokenEnv, desc.TokenEnv))
	if err != nil {
		return err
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
	if err := g.Infra.Provision(ctx, p); err != nil {
		return err
	}
	// 4. Ports on this machine.
	app, cms, err := g.ports(name, dir, o.AppPort, o.CMSPort)
	if err != nil {
		return err
	}
	agent.Set("SITE_URL", fmt.Sprintf("http://localhost:%d", app))
	pdir := config.ProjectDir(name)
	if err := stack.Write(filepath.Join(pdir, "stack.env")); err != nil {
		return err
	}
	if err := agent.Write(filepath.Join(pdir, "agent.env")); err != nil {
		return err
	}
	g.say("credentials: %s (stack.env, agent.env; mode 0600)", pdir)
	g.say("mongo: database %s, user %s (only this database); redis: user %s (only keys %s*)", p.DB, p.MongoUser, p.RedisUser, p.KeyPrefix)

	// 5. The agent's workspace and the role of the host's Claude sessions, as
	// the profile asks (isolation.agent_workspace, isolation.host_role).
	ws, err := g.workspace(ctx, dir, name, setup)
	if err != nil {
		return err
	}
	if setup.HostRole != "" && setup.AgentWorkspace == config.WorkspaceOwnClone {
		if err := setHostRole(dir, setup.HostRole); err != nil {
			return err
		}
		g.say("host: Claude sessions in this checkout run as %s (%s)", setup.HostRole, hostSettings)
	}

	// 6. Files in the repository.
	data := tmplData{Name: name, GoVersion: detectGoVersion(dir), Network: g.Names.Network, MongoHost: g.Names.Mongo, RedisHost: g.Names.Redis,
		Forge: forgeName, ForgeImage: forge.Image}
	if err := g.render(dir, data, o.Force); err != nil {
		return err
	}
	local := &config.EnvFile{Values: map[string]string{}, Header: []string{"# Written by hdf for this machine. Not committed."}}
	local.Set("HDF_PROJECT", name)
	local.Set("HDF_APP_PORT", strconv.Itoa(app))
	local.Set("HDF_CMS_PORT", strconv.Itoa(cms))
	local.Set("HDF_STACK_ENV", filepath.Join(pdir, "stack.env"))
	local.Set("HDF_AGENT_ENV", filepath.Join(pdir, "agent.env"))
	local.Set("HDF_BIN", bin)
	local.Set("HDF_PLUGINS", plugins)
	local.Set("HDF_ADAPTERS", adapters)
	local.Set("HDF_TRACKER_HOSTS", trackerHosts(desc))
	local.Set("HDF_FORGE_HOSTS", forgeHosts(forge))
	local.Set("HDF_WORKSPACE", ws)
	if err := local.Write(filepath.Join(dir, ".devcontainer", ".env")); err != nil {
		return err
	}
	if err := ensureIgnored(dir, ".devcontainer/.env", ".hdf/", hostSettings); err != nil {
		return err
	}
	// Docker would create the shared .hdf folder as root on Linux.
	if err := os.MkdirAll(filepath.Join(dir, ".hdf"), 0o755); err != nil {
		return err
	}

	g.say("")
	g.say("  site of the agent: http://localhost:%d   its CMS: http://localhost:%d", app, cms)
	g.say("  optional test data: hdf project seed --from-container gosite-mongo --db %s", p.DB)
	g.say("  review and commit the .devcontainer/ files on this branch")
	if oldName != "" {
		g.say("")
		g.say("  renamed from %s: the agent stack, database users, ports and Claude login of %s stay until you run:", oldName, oldName)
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
			"A new name makes a new agent stack: new database users, new ports and a new Claude login (the login in the old volume stays behind). "+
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
func (g *Gosite) recordAgentAuth(dir string, setup *config.Setup, flag string) error {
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

func (g *Gosite) handleEnv(dir, name string, move bool) error {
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
		return errors.New(".env is in the project folder, so the agent would read it. Run again with --move-env: it moves .env to ~/.config/gosite/ and leaves a link that only this machine can follow")
	}
	dst := filepath.Join(g.Home, ".config", "gosite", name+".env")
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

func (g *Gosite) branch(ctx context.Context, dir string) error {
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
func (g *Gosite) linuxBinary(ctx context.Context) (string, string, error) {
	arch := g.Arch
	if arch == "" {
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
		return "", "", fmt.Errorf("%s is missing: run `make install` in the cli folder of the hdf repository", bin)
	}
	return bin, arch, nil
}

// ports picks a free pair for this project and remembers it in ports.env.
func (g *Gosite) ports(name, dir string, wantApp, wantCMS int) (int, int, error) {
	file := filepath.Join(config.ProjectDir(name), "ports.env")
	saved, err := config.ReadEnv(file)
	if err != nil {
		return 0, 0, err
	}
	taken := map[int]bool{}
	others, _ := filepath.Glob(filepath.Join(config.Dir(), "projects", "*", "ports.env"))
	for _, f := range others {
		if filepath.Dir(f) == config.ProjectDir(name) {
			continue
		}
		e, err := config.ReadEnv(f)
		if err != nil {
			continue
		}
		for _, k := range []string{"HDF_APP_PORT", "HDF_CMS_PORT"} {
			if n, err := strconv.Atoi(e.Values[k]); err == nil {
				taken[n] = true
			}
		}
	}
	app, cms := wantApp, wantCMS
	if app == 0 && cms == 0 {
		a, _ := strconv.Atoi(saved.Values["HDF_APP_PORT"])
		c, _ := strconv.Atoi(saved.Values["HDF_CMS_PORT"])
		if a > 0 && c > 0 && !taken[a] && !taken[c] {
			app, cms = a, c // keep: the stack may be running on them
		}
	}
	if app == 0 || cms == 0 {
		found := false
		for p := 8014; p < 8114; p += 2 {
			if !taken[p] && !taken[p+1] && free(p) && free(p+1) {
				app, cms, found = p, p+1, true
				break
			}
		}
		if !found {
			return 0, 0, errors.New("no free pair of ports between 8014 and 8113: pass --app-port and --cms-port")
		}
	} else if taken[app] || taken[cms] {
		return 0, 0, fmt.Errorf("port %d or %d is used by another hdf project", app, cms)
	}
	saved.Set("HDF_APP_PORT", strconv.Itoa(app))
	saved.Set("HDF_CMS_PORT", strconv.Itoa(cms))
	return app, cms, saved.Write(file)
}

func free(port int) bool {
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

func (g *Gosite) render(dir string, data tmplData, force bool) error {
	root := "gosite/devcontainer"
	return fs.WalkDir(gositeFS, root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := gositeFS.ReadFile(path)
		if err != nil {
			return err
		}
		t, err := template.New(path).Option("missingkey=error").Parse(string(raw))
		if err != nil {
			return err
		}
		var b bytes.Buffer
		if err := t.Execute(&b, data); err != nil {
			return err
		}
		rel := strings.TrimPrefix(path, root+"/")
		dst := filepath.Join(dir, ".devcontainer", rel)
		mode := os.FileMode(0o644)
		if rel == "hdf-entrypoint.sh" || rel == "hdf-claude" {
			mode = 0o755
		}
		cur, err := os.ReadFile(dst)
		switch {
		case err == nil && bytes.Equal(cur, b.Bytes()):
			g.say("  unchanged  .devcontainer/%s", rel)
			return nil
		case err == nil && !force:
			g.say("  kept       .devcontainer/%s (it differs; --force replaces it)", rel)
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		verb := "created"
		if err == nil {
			verb = "replaced"
		}
		if err := os.WriteFile(dst, b.Bytes(), mode); err != nil {
			return err
		}
		if err := os.Chmod(dst, mode); err != nil {
			return err
		}
		g.say("  %-10s .devcontainer/%s", verb, rel)
		return nil
	})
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

var goFromRE = regexp.MustCompile(`(?m)^FROM\s+golang:([0-9]+\.[0-9]+(?:\.[0-9]+)?)`)
var goModRE = regexp.MustCompile(`(?m)^go\s+([0-9]+\.[0-9]+(?:\.[0-9]+)?)`)
var projectRE = regexp.MustCompile(`(?m)^\s*const\s+Project\s*=\s*"([^"]+)"`)

// detectGoVersion follows the project's dev image, then go.mod.
func detectGoVersion(dir string) string {
	if b, err := os.ReadFile(filepath.Join(dir, "deploy", "Dockerfile.dev")); err == nil {
		if m := goFromRE.FindSubmatch(b); m != nil {
			return string(m[1])
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil {
		if m := goModRE.FindSubmatch(b); m != nil {
			return string(m[1])
		}
	}
	return "1.26"
}

// detectKeyPrefix reads gosite's `const Project` (the Redis key prefix).
func detectKeyPrefix(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "internal", "config", "config.go"))
	if err != nil {
		return ""
	}
	if m := projectRE.FindSubmatch(b); m != nil {
		return string(m[1]) + ":"
	}
	return ""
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

// Remove takes the project out of the agent infrastructure.
func (g *Gosite) Remove(ctx context.Context, o RemoveOptions) error {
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
	if found := g.unsavedWork(ctx, workspaceDir(name)); found != "" && !o.DropWork {
		return fmt.Errorf("the agent's workspace %s has %s: push or copy them, or run again with --drop-work", workspaceDir(name), found)
	}
	p, _, _, err := g.project(name, "", nil)
	if err != nil {
		return err
	}
	if _, err := g.R.Run(ctx, nil, g.Engine.Or().Bin, g.Engine.Or().ComposeArgs("-p", "hdf-"+name, "down", "--volumes", "--remove-orphans")...); err != nil {
		return err
	}
	g.say("stopped the agent stack hdf-%s and removed its volumes", name)
	if err := g.Infra.Up(ctx); err != nil {
		return err
	}
	if err := g.Infra.Deprovision(ctx, p, o.DropData); err != nil {
		return err
	}
	if o.DropData {
		g.say("removed users and data of %s from the agent infrastructure", name)
	} else {
		g.say("removed users of %s (data kept; --drop-data removes it)", name)
	}
	if o.RestoreEnv && own {
		envPath := filepath.Join(dir, ".env")
		src := filepath.Join(g.Home, ".config", "gosite", name+".env")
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

// SeedOptions are the flags of `hdf project seed`.
type SeedOptions struct {
	Name          string
	Dir           string
	FromContainer string
	FromDB        string
	File          string
}

// Seed loads test data into the project's agent database.
func (g *Gosite) Seed(ctx context.Context, o SeedOptions) error {
	dir, err := filepath.Abs(o.Dir)
	if err != nil {
		return err
	}
	name, err := ProjectName(dir, o.Name)
	if err != nil {
		return err
	}
	if _, err := os.Stat(config.ProjectDir(name)); err != nil {
		return fmt.Errorf("%s is not set up: run hdf project init first", name)
	}
	p, _, _, err := g.project(name, "", nil)
	if err != nil {
		return err
	}
	var data string
	switch {
	case o.File != "" && o.FromContainer != "":
		return errors.New("use --file or --from-container, not both")
	case o.File != "":
		b, err := os.ReadFile(o.File)
		if err != nil {
			return err
		}
		data = string(b)
	case o.FromContainer != "":
		db := o.FromDB
		if db == "" {
			db = p.DB
		}
		if data, err = g.Infra.Export(ctx, o.FromContainer, db); err != nil {
			return err
		}
	default:
		return errors.New("give --from-container NAME [--db NAME] or --file PATH")
	}
	if strings.TrimSpace(data) == "" {
		return errors.New("the source has no documents")
	}
	if err := g.Infra.Up(ctx); err != nil {
		return err
	}
	n, err := g.Infra.Seed(ctx, p, data)
	if err != nil {
		return err
	}
	g.say("loaded %d collections into %s (agent database)", n, p.DB)
	return nil
}
