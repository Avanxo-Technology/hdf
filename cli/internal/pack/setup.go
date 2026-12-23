package pack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
	"github.com/Avanxo-Technology/hdf/cli/internal/engine"
	"github.com/Avanxo-Technology/hdf/cli/internal/sys"
	"github.com/Avanxo-Technology/hdf/cli/tracker"
)

// Keys of agent.env that a person adds (hdf project keys). The tracker's
// token is the one its adapter names (tracker.Description.TokenEnv).
const (
	keyAPI       = "ANTHROPIC_API_KEY"
	keyOAuth     = "CLAUDE_CODE_OAUTH_TOKEN"
	keyQA        = "QA_BASIC_AUTH" // optional: user:password of a QA site behind basic auth
	claudeVolume = "claude"        // compose volume with the agent's Claude login
)

// agentKeys are the agent's credentials in agent.env for an agent_auth value
// and the token variables of the forge and the tracker. With session the
// Claude token is optional: a login inside the container (hdf agent login)
// does the same.
func agentKeys(auth, forgeKey, trackerKey string) []string {
	var keys []string
	if auth == config.AuthSession {
		keys = []string{forgeKey, trackerKey, keyOAuth}
	} else {
		keys = []string{keyAPI, forgeKey, trackerKey}
	}
	return slices.DeleteFunc(keys, func(k string) bool { return k == "" })
}

// requiredKeys are the keys without which the agent cannot start.
func requiredKeys(auth, forgeKey, trackerKey string) []string {
	return slices.DeleteFunc(agentKeys(auth, forgeKey, trackerKey), func(k string) bool { return k == keyOAuth })
}

// describeTracker asks the adapter the profile names
// (workflow.tracker_adapter) for its token, hosts and transitions. It needs
// no token and no network. Tests replace it.
var describeTracker = func(setup config.Setup) (tracker.Description, error) {
	if setup.Tracker == "" {
		return tracker.Description{}, errors.New("profile: workflow.tracker_adapter is not set (the organization's profile names its tracker adapter)")
	}
	path, err := tracker.Lookup(config.AdaptersDir(), setup.Tracker)
	if err != nil {
		return tracker.Description{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return (&tracker.Exec{Path: path, Config: setup.TrackerConfig}).Describe(ctx)
}

// trackerHosts is the HDF_TRACKER_HOSTS value for a tracker: its hosts, for
// the agent's firewall.
func trackerHosts(d tracker.Description) string { return strings.Join(d.Hosts, " ") }

// claudeLogin reports whether the Claude volume of a project's agent stack
// holds a login (hdf agent login). It looks with the agent's own image, which
// exists once the volume does. Tests replace it.
var claudeLogin = func(dir, project string) bool {
	e, _, err := engine.Machine{}.Resolve()
	if err != nil {
		return false
	}
	vol := LoginVolume(project)
	if exec.Command(e.Bin, "volume", "inspect", vol).Run() != nil {
		return false
	}
	compose, _ := os.ReadFile(filepath.Join(dir, ".devcontainer", "compose.yml"))
	m := imageRE.FindSubmatch(compose)
	if m == nil {
		return false
	}
	return exec.Command(e.Bin, "run", "--rm", "--pull", "never", "--network", "none", "--entrypoint", "test",
		"-v", vol+":/c:ro", string(m[1]), "-s", "/c/.credentials.json").Run() == nil
}

var imageRE = regexp.MustCompile(`(?m)^\s+image:\s*(\S+)`)

// ProjectName is the name of the project in dir: the flag, else the name the
// checkout is set up with (.devcontainer/.env), else meta.name of the project
// profile, else the folder name.
func ProjectName(dir, flag string) (string, error) {
	name := flag
	if name == "" {
		name = setupName(dir)
	}
	if name == "" {
		name = profileName(dir)
	}
	if name == "" {
		name = strings.ToLower(filepath.Base(dir))
	}
	return name, config.ValidName(name)
}

// setupName is the project name in the checkout's .devcontainer/.env.
func setupName(dir string) string {
	local, err := config.ReadEnv(filepath.Join(dir, ".devcontainer", ".env"))
	if err != nil {
		return ""
	}
	return local.Values["HDF_PROJECT"]
}

func profileName(dir string) string {
	setup, err := config.LoadSetup(dir)
	if err != nil {
		return ""
	}
	return setup.Name
}

// hostSettings is the Claude Code settings file of this machine in the
// developer's checkout. git ignores it; the agent's own clone never has it.
const hostSettings = ".claude/settings.local.json"

// workspaceDir is where earlier versions of hdf kept one clone of the agent
// per project. hdf project remove deletes it.
func workspaceDir(name string) string { return filepath.Join(config.ProjectDir(name), "workspace") }

// NotReady lists what keeps a project's agent environment from being ready.
type NotReady struct{ Problems []string }

func (e *NotReady) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "the agent environment is not ready (%d to fix):", len(e.Problems))
	for _, p := range e.Problems {
		b.WriteString("\n  - " + p)
	}
	b.WriteString("\nFix them, then run: hdf project check")
	return b.String()
}

// Check reports whether the agent environment of the project in dir is
// ready: the profile names the agent's branches and limits, the agent has its
// keys, and the host sessions have the role the profile asks for. hdf project init runs it at the end and
// hdf agent up before it starts the container. It returns *NotReady when
// something is missing.
func Check(dir string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	var problems []string
	add := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }

	setup, err := config.LoadSetup(dir)
	setupOK := err == nil
	if err != nil {
		add("%v (hdf/org-profile.yml comes from the organization's plugin; hdf/profile.yml is the project's profile)", err)
	} else {
		for _, b := range []struct {
			path string
			list []string
		}{{"repository.branches.work", setup.WorkBranches}, {"repository.branches.qa", setup.QABranches}} {
			if len(b.list) == 0 || slices.Contains(b.list, "REQUIRED") {
				add("hdf/profile.yml: set %s; it is REQUIRED until the project names its branches (rules 4 and 5)", b.path)
			}
		}
	}
	var forge Forge
	if setupOK {
		f, ferr := forgeOf(setup.Forge)
		if ferr != nil {
			add("%v", ferr)
		}
		forge = f
	}

	local, err := config.ReadEnv(filepath.Join(dir, ".devcontainer", ".env"))
	if err != nil {
		return err
	}
	if len(local.Keys) == 0 {
		add(".devcontainer/.env is missing: run hdf project init")
		return &NotReady{problems}
	}

	var desc tracker.Description
	if setupOK {
		d, derr := describeTracker(setup)
		if derr != nil {
			add("tracker: %v", derr)
		} else {
			desc = d
			if got := local.Values["HDF_TRACKER_HOSTS"]; got != trackerHosts(d) {
				add(".devcontainer/.env: the agent's firewall has the tracker hosts %q, the adapter needs %q: run hdf project init", got, trackerHosts(d))
			}
			if a := local.Values["HDF_ADAPTERS"]; a == "" {
				add(".devcontainer/.env has no HDF_ADAPTERS: run hdf project init")
			} else if _, err := tracker.Lookup(a, setup.Tracker); err != nil {
				add("the agent container has no tracker adapter: %v", err)
			}
		}
	}

	agentEnv := local.Values["HDF_AGENT_ENV"]
	agent, err := config.ReadEnv(agentEnv)
	if err != nil {
		return err
	}
	var empty []string
	if forge.TokenEnv != "" && local.Values["HDF_FORGE_HOSTS"] != forgeHosts(forge) {
		add(".devcontainer/.env: the agent's firewall has the forge hosts %q, the forge needs %q: run hdf project init", local.Values["HDF_FORGE_HOSTS"], forgeHosts(forge))
	}
	if setupOK && strings.TrimSpace(agent.Values[keyQA]) != "" && local.Values["HDF_QA_ORIGIN"] != setup.QAOrigin {
		add(".devcontainer/.env: the agent's browser signs in to %q, the profile's QA is %q: run hdf project init", local.Values["HDF_QA_ORIGIN"], setup.QAOrigin)
	}
	for _, k := range requiredKeys(setup.AgentAuth, forge.TokenEnv, desc.TokenEnv) {
		if strings.TrimSpace(agent.Values[k]) == "" {
			empty = append(empty, k)
		}
	}
	if len(empty) > 0 {
		add("%s: %s missing: run hdf project keys", agentEnv, strings.Join(empty, ", "))
	}
	if setup.AgentAuth == config.AuthSession {
		switch {
		case strings.TrimSpace(agent.Values[keyAPI]) != "":
			// Claude Code prefers the key to the subscription and bills the Console.
			add("%s: remove %s; the profile asks for a Claude subscription (isolation.agent_auth: session), and Claude Code would use the key", agentEnv, keyAPI)
		case strings.TrimSpace(agent.Values[keyOAuth]) == "" && !claudeLogin(dir, local.Values["HDF_PROJECT"]):
			add("the agent has no Claude login: run hdf project keys and paste a token from `claude setup-token`, or log in inside the container with hdf agent login")
		}
	}

	// The project's agent files, and the files hdf generates from them: a
	// change to hdf/agent/compose.yml, to the forge or to hdf needs init.
	if spec, serr := ReadAgentSpec(dir); serr != nil {
		add("%v", serr)
	} else if setupOK && forge.TokenEnv != "" {
		hosts, _ := config.LoadHosts(dir) // the profiles read: setupOK
		files, base, rerr := renderAgent(local.Values["HDF_PROJECT"], setup.Forge, spec, hosts)
		if rerr != nil {
			return rerr
		}
		var stale []string
		for rel, want := range files {
			if got, err := os.ReadFile(filepath.Join(dir, ".devcontainer", rel)); err != nil || !bytes.Equal(got, want) {
				stale = append(stale, ".devcontainer/"+rel)
			}
		}
		sort.Strings(stale)
		if len(stale) > 0 {
			add("%s differ from what hdf generates for hdf/agent/ and the profile: run hdf project init and commit them", strings.Join(stale, ", "))
		}
		if local.Values["HDF_AGENT_BASE"] != base {
			add(".devcontainer/.env names the base image %q, hdf builds %q: run hdf project init", local.Values["HDF_AGENT_BASE"], base)
		}
		if spec.Port > 0 && local.Values["HDF_APP_PORT"] == "" {
			add(".devcontainer/.env has no HDF_APP_PORT for x-hdf-agent.port: run hdf project init")
		}
	}
	if setupOK {
		if missing := setup.Limits.Missing(); len(missing) > 0 {
			add("hdf/profile.yml: set isolation.limits (%s); an agent does not start without its limits (for example memory: 4g, cpus: 2, processes: 512, max_minutes: 120)", strings.Join(missing, ", "))
		}
	}

	if setup.HostRole != "" {
		if setup.AgentWorkspace != config.WorkspaceOwnClone {
			// The container would read the host's settings and take the role too.
			add("the profile sets isolation.host_role, which needs isolation.agent_workspace: %s", config.WorkspaceOwnClone)
		} else if role, _ := hostRole(dir); role != setup.HostRole {
			add("%s: Claude sessions on this machine must run as %s (isolation.host_role, rule 19): run hdf project init", hostSettings, setup.HostRole)
		}
	}

	if len(problems) > 0 {
		return &NotReady{problems}
	}
	return nil
}

// CloneWorkspace clones the developer's checkout into ws for one agent
// environment and points origin at the same remote, so the agent fetches and
// pushes on its own.
func CloneWorkspace(ctx context.Context, r sys.Runner, dir, ws string) error {
	if err := os.MkdirAll(filepath.Dir(ws), 0o700); err != nil {
		return err
	}
	if _, err := r.Run(ctx, nil, "git", "-C", dir, "clone", "--quiet", "--no-hardlinks", dir, ws); err != nil {
		return fmt.Errorf("clone the agent's workspace: %w", err)
	}
	if url, err := r.Run(ctx, nil, "git", "-C", dir, "remote", "get-url", "origin"); err == nil && strings.TrimSpace(url) != "" {
		if _, err := r.Run(ctx, nil, "git", "-C", ws, "remote", "set-url", "origin", strings.TrimSpace(url)); err != nil {
			return err
		}
	}
	// Where the clone began: commits the developer has not pushed are not the
	// agent's work.
	if _, err := r.Run(ctx, nil, "git", "-C", ws, "update-ref", "refs/remotes/hdf/start", "HEAD"); err != nil {
		return err
	}
	if _, err := r.Run(ctx, nil, "git", "-C", ws, "fetch", "--quiet", "--no-tags", ".", "+refs/tags/*:refs/remotes/hdf/tags/*"); err != nil {
		return err
	}
	// The container mounts this folder read-only.
	return os.MkdirAll(filepath.Join(ws, ".git", "hooks"), 0o755)
}

// LoginVolume is the volume with the Claude login of a project's agent.
func LoginVolume(project string) string { return "hdf-" + project + "_" + claudeVolume }

// ForgeToken is the variable of the agent's forge token.
func ForgeToken(forge string) (string, error) {
	f, err := forgeOf(forge)
	return f.TokenEnv, err
}

// setHostRole writes the role of Claude sessions on this machine into the
// checkout's local settings, keeping the other settings. An empty role
// removes it.
func setHostRole(dir, role string) error {
	path := filepath.Join(dir, hostSettings)
	settings := map[string]any{}
	if b, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(b, &settings); err != nil {
			return fmt.Errorf("%s: %w", hostSettings, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	env, _ := settings["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
	}
	if role == "" {
		if _, ok := env["HDF_AGENT_ROLE"]; !ok {
			return nil
		}
		delete(env, "HDF_AGENT_ROLE")
	} else {
		env["HDF_AGENT_ROLE"] = role
	}
	if len(env) == 0 {
		delete(settings, "env")
	} else {
		settings["env"] = env
	}
	b, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// hostRole reads the role of Claude sessions on this machine.
func hostRole(dir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dir, hostSettings))
	if err != nil {
		return "", err
	}
	var s struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return "", err
	}
	return s.Env["HDF_AGENT_ROLE"], nil
}

// unsavedWork describes work in the agent's clone that exists nowhere else:
// uncommitted changes, or commits on no remote branch.
func (g *Project) unsavedWork(ctx context.Context, ws string) string {
	if !isGitDir(ws) {
		return ""
	}
	var found []string
	if out, err := g.git(ctx, ws, "status", "--porcelain"); err != nil || out != "" {
		found = append(found, "uncommitted changes")
	}
	if out, err := g.git(ctx, ws, "log", "--oneline", "--branches", "--not", "--remotes"); err != nil || out != "" {
		found = append(found, "commits that are on no remote branch")
	}
	return strings.Join(found, " and ")
}

func isGitDir(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}
