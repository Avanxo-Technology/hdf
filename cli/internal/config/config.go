// Package config reads the HDF profiles of a project and the CLI's own
// directories under ~/.config/hdf.
package config

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Dir is the CLI's configuration directory (HDF_CONFIG_DIR, else ~/.config/hdf).
func Dir() string {
	if v := os.Getenv("HDF_CONFIG_DIR"); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".hdf"
	}
	return filepath.Join(home, ".config", "hdf")
}

// AdaptersDir holds the tracker adapters for this system (HDF_ADAPTERS_DIR,
// else <Dir>/adapters/<os>-<arch>). The agent container mounts the Linux one.
func AdaptersDir() string {
	if v := os.Getenv("HDF_ADAPTERS_DIR"); v != "" {
		return v
	}
	return filepath.Join(Dir(), "adapters", runtime.GOOS+"-"+runtime.GOARCH)
}

// ProjectDir holds one project's agent files (credentials, ports).
func ProjectDir(name string) string { return filepath.Join(Dir(), "projects", name) }

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

// ValidName reports whether a project name is safe for Docker, Mongo and Redis.
func ValidName(name string) error {
	if !nameRE.MatchString(name) {
		return fmt.Errorf("project name %q: use lowercase letters, digits and dashes (max 41)", name)
	}
	return nil
}

// Profile holds the fields the CLI reads from the merged profiles.
type Profile struct {
	// Tracker names the adapter (workflow.tracker_adapter): hdf-tracker-<name>.
	Tracker string
	// ProjectID is the project in the tracker (workflow.tracker_project_id).
	ProjectID string
	// TrackerConfig is what the adapter gets: host (workflow.tracker_host),
	// project and the tracker's own options (workflow.tracker_options).
	TrackerConfig map[string]string
	States        map[string]string // HDF state -> tracker status
	Timezone      *time.Location
	RequireTask   bool
	RequireHP     bool
	TelemetrySink string
	Marker        string
	// WIPLimitHP is limits.wip_limit_hp; 0 while the profile leaves it REQUIRED.
	WIPLimitHP   int
	BlockedInWIP bool
	// Handoff is workflow.handoff.generator_to_evaluator: HandoffAutomatic
	// starts the Evaluator when the Generator leaves the task in evaluating.
	Handoff string
	// DeliveryNeedsDeployment is workflow.delivery_needs_deployment: a task
	// moves to delivery only after a deployment note of its current attempt,
	// or with --reason no_release. For an organization whose delivery means
	// "in production".
	DeliveryNeedsDeployment bool
}

// HandoffAutomatic is the workflow.handoff.generator_to_evaluator value that
// starts the Evaluator after the Generator without a person in between.
const HandoffAutomatic = "automatic"

type rawProfile struct {
	Workflow struct {
		rawTracker   `yaml:",inline"`
		Timezone     string            `yaml:"timezone"`
		States       map[string]string `yaml:"states"`
		RequireTask  *bool             `yaml:"require_task_before_work"`
		RequireHP    *bool             `yaml:"require_hp_before_execution"`
		BlockedInWIP *bool             `yaml:"blocked_counts_in_wip"`
		NeedsDeploy  *bool             `yaml:"delivery_needs_deployment"`
		Handoff      struct {
			GeneratorToEvaluator string `yaml:"generator_to_evaluator"`
		} `yaml:"handoff"`
	} `yaml:"workflow"`
	Limits struct {
		WIPLimitHP string `yaml:"wip_limit_hp"`
	} `yaml:"limits"`
	Telemetry struct {
		Sink   string `yaml:"sink"`
		Marker string `yaml:"marker"`
	} `yaml:"telemetry"`
}

// LoadProfile reads hdf/org-profile.yml and hdf/profile.yml from a project.
// Project values win where both set a scalar.
func LoadProfile(projectDir string) (Profile, error) {
	var org, proj rawProfile
	if err := readYAML(filepath.Join(projectDir, "hdf", "org-profile.yml"), &org); err != nil {
		return Profile{}, err
	}
	if err := readYAML(filepath.Join(projectDir, "hdf", "profile.yml"), &proj); err != nil {
		return Profile{}, err
	}
	p := Profile{
		Tracker:                 firstStr(proj.Workflow.Tracker, org.Workflow.Tracker),
		TrackerConfig:           trackerConfig(org.Workflow.rawTracker, proj.Workflow.rawTracker),
		States:                  org.Workflow.States,
		RequireTask:             firstBool(proj.Workflow.RequireTask, org.Workflow.RequireTask),
		RequireHP:               firstBool(proj.Workflow.RequireHP, org.Workflow.RequireHP),
		TelemetrySink:           firstStr(proj.Telemetry.Sink, org.Telemetry.Sink),
		Marker:                  firstStr(proj.Telemetry.Marker, org.Telemetry.Marker),
		BlockedInWIP:            firstBool(proj.Workflow.BlockedInWIP, org.Workflow.BlockedInWIP),
		DeliveryNeedsDeployment: firstBool(proj.Workflow.NeedsDeploy, org.Workflow.NeedsDeploy),
		Handoff:                 firstStr(proj.Workflow.Handoff.GeneratorToEvaluator, org.Workflow.Handoff.GeneratorToEvaluator),
	}
	if n, err := strconv.Atoi(firstStr(proj.Limits.WIPLimitHP, org.Limits.WIPLimitHP)); err == nil && n > 0 {
		p.WIPLimitHP = n
	}
	tz := firstStr(proj.Workflow.Timezone, org.Workflow.Timezone)
	if tz == "" {
		return Profile{}, errors.New("profile: workflow.timezone is not set")
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return Profile{}, fmt.Errorf("profile: timezone %q: %w", tz, err)
	}
	p.Timezone = loc
	p.ProjectID = p.TrackerConfig["project"]
	if p.Tracker == "" {
		return Profile{}, errors.New("profile: workflow.tracker_adapter is not set (the organization's profile names its tracker adapter)")
	}
	if p.ProjectID == "" {
		return Profile{}, errors.New("profile: workflow.tracker_project_id is not set")
	}
	if len(p.States) == 0 {
		return Profile{}, errors.New("profile: workflow.states is empty")
	}
	if want := p.Tracker + "-internal-notes"; p.TelemetrySink != want {
		return Profile{}, fmt.Errorf("profile: telemetry.sink is %q; with workflow.tracker_adapter %s this CLI writes %s", p.TelemetrySink, p.Tracker, want)
	}
	if p.Marker != "" && p.Marker != "hdf:v1" {
		return Profile{}, fmt.Errorf("profile: telemetry.marker %q is not supported (hdf:v1)", p.Marker)
	}
	return p, nil
}

// Workspace values of isolation.agent_workspace.
const (
	WorkspaceOwnClone = "own_clone" // the agent works in a clone of its own
	WorkspaceCheckout = "checkout"  // the agent works in the developer's checkout
)

// Agent auth values of isolation.agent_auth: how the agent's Claude Code
// signs in.
const (
	// AuthSession uses a Claude subscription: a token from `claude
	// setup-token` in agent.env.
	AuthSession = "session"
	// AuthAPIKey uses an Anthropic Console key (ANTHROPIC_API_KEY).
	AuthAPIKey = "api_key"
)

// PermissionModes are the values of isolation.agent_permission_mode: the
// --permission-mode choices of Claude Code.
var PermissionModes = []string{"acceptEdits", "auto", "bypassPermissions", "default", "dontAsk", "manual", "plan"}

// Setup holds the profile values that decide whether a project's agent
// environment is ready (hdf project check).
type Setup struct {
	// Name is meta.name of the project profile ("" when it is not set).
	Name string
	// Forge is repository.forge: where the code is hosted (default github).
	Forge string
	// Repo is repository.repo (owner/name).
	Repo string
	// WorkBranches and QABranches are repository.branches.work and .qa. A value
	// can be a branch name or a pattern such as feature/*. "REQUIRED" means
	// the profile authority has not set it.
	WorkBranches []string
	QABranches   []string
	// HostRole is isolation.host_role: the role of Claude sessions on the
	// developer's host ("" leaves them without a role).
	HostRole string
	// AgentWorkspace is isolation.agent_workspace (default WorkspaceCheckout).
	AgentWorkspace string
	// AgentAuth is isolation.agent_auth (default AuthAPIKey).
	AgentAuth string
	// AgentPermissionMode is isolation.agent_permission_mode: the Claude Code
	// permission mode of the sessions `hdf agent run` starts ("" when unset).
	AgentPermissionMode string
	// ProjectAgentAuth is true when the project profile sets agent_auth
	// itself; hdf project init records the choice there when it does not.
	ProjectAgentAuth bool
	// Tracker names the tracker adapter (workflow.tracker_adapter), and
	// TrackerConfig is what it gets: host, project when set, and options.
	Tracker       string
	TrackerConfig map[string]string
	// AgentName and AgentEmail sign the agent's commits
	// (repository.agent_author.name and .email).
	AgentName, AgentEmail string
	// MaintainerAllowed and MaintainerMaxHours are isolation.maintainer:
	// whether a person may switch on the maintainer role (`hdf role use`) and
	// for how long at most. A project value wins; check-profile keeps it
	// stricter than the organization's.
	MaintainerAllowed  bool
	MaintainerMaxHours int
	// Limits is isolation.limits: what one agent environment may use.
	Limits Limits
	// Keys is isolation.keys of the project profile: the project's own keys
	// in agent.env, and where each goes.
	Keys map[string]ProjectKey
	// QAOrigin is the origin (scheme://host[:port]) of environments.qa.url in
	// the project profile, "" while it is not set. The agent's browser sends
	// QA_BASIC_AUTH to this origin only.
	QAOrigin string
}

type rawSetup struct {
	Meta struct {
		Name string `yaml:"name"`
	} `yaml:"meta"`
	Repository rawRepo `yaml:"repository"`
	// Github is the block's old name: a profile that still has it fails.
	Github    any `yaml:"github"`
	Isolation struct {
		HostRole       string `yaml:"host_role"`
		AgentWorkspace string `yaml:"agent_workspace"`
		AgentAuth      string `yaml:"agent_auth"`
		PermissionMode string `yaml:"agent_permission_mode"`
		Maintainer     struct {
			Allowed  *bool `yaml:"allowed"`
			MaxHours *int  `yaml:"max_hours"`
		} `yaml:"maintainer"`
		Limits Limits                `yaml:"limits"`
		Keys   map[string]ProjectKey `yaml:"keys"`
	} `yaml:"isolation"`
	Workflow     rawTracker `yaml:"workflow"`
	Environments struct {
		QA struct {
			URL string `yaml:"url"`
		} `yaml:"qa"`
	} `yaml:"environments"`
}

// rawRepo is the repository block of a profile.
type rawRepo struct {
	Forge       string `yaml:"forge"`
	Repo        string `yaml:"repo"`
	AgentAuthor struct {
		Name  string `yaml:"name"`
		Email string `yaml:"email"`
	} `yaml:"agent_author"`
	Branches struct {
		Work any `yaml:"work"`
		QA   any `yaml:"qa"`
	} `yaml:"branches"`
}

// rawTracker is the tracker part of workflow in a profile.
type rawTracker struct {
	Tracker   string         `yaml:"tracker_adapter"`
	ProjectID any            `yaml:"tracker_project_id"`
	Host      string         `yaml:"tracker_host"`
	Options   map[string]any `yaml:"tracker_options"`
}

// trackerConfig merges the tracker settings: project values win.
func trackerConfig(org, proj rawTracker) map[string]string {
	c := map[string]string{}
	for _, m := range []map[string]any{org.Options, proj.Options} {
		for k, v := range m {
			c[k] = scalar(v)
		}
	}
	if h := firstStr(proj.Host, org.Host); h != "" {
		c["host"] = h
	}
	if id := firstStr(scalar(proj.ProjectID), scalar(org.ProjectID)); id != "" && id != "REQUIRED" {
		c["project"] = id
	}
	return c
}

// LoadSetup reads the setup values from hdf/org-profile.yml and
// hdf/profile.yml. Project values win where both are set.
func LoadSetup(projectDir string) (Setup, error) {
	var org, proj rawSetup
	if err := readYAML(filepath.Join(projectDir, "hdf", "org-profile.yml"), &org); err != nil {
		return Setup{}, err
	}
	if err := readYAML(filepath.Join(projectDir, "hdf", "profile.yml"), &proj); err != nil {
		return Setup{}, err
	}
	for f, r := range map[string]rawSetup{"org-profile.yml": org, "profile.yml": proj} {
		if r.Github != nil {
			return Setup{}, fmt.Errorf("hdf/%s: the github block is not read any more: move it to repository (HDF core 0.4.0)", f)
		}
	}
	pr, or := proj.Repository, org.Repository
	s := Setup{
		Name:                proj.Meta.Name,
		Forge:               firstStr(pr.Forge, or.Forge, "github"),
		Repo:                firstStr(pr.Repo, or.Repo),
		HostRole:            firstStr(proj.Isolation.HostRole, org.Isolation.HostRole),
		AgentWorkspace:      firstStr(proj.Isolation.AgentWorkspace, org.Isolation.AgentWorkspace),
		AgentAuth:           firstStr(proj.Isolation.AgentAuth, org.Isolation.AgentAuth),
		ProjectAgentAuth:    proj.Isolation.AgentAuth != "",
		AgentPermissionMode: firstStr(proj.Isolation.PermissionMode, org.Isolation.PermissionMode),
		Tracker:             firstStr(proj.Workflow.Tracker, org.Workflow.Tracker),
		TrackerConfig:       trackerConfig(org.Workflow, proj.Workflow),
		AgentName:           firstStr(pr.AgentAuthor.Name, or.AgentAuthor.Name, "HDF Agent"),
		AgentEmail:          firstStr(pr.AgentAuthor.Email, or.AgentAuthor.Email),
		MaintainerAllowed:   firstBool(proj.Isolation.Maintainer.Allowed, org.Isolation.Maintainer.Allowed),
	}
	for _, h := range []*int{proj.Isolation.Maintainer.MaxHours, org.Isolation.Maintainer.MaxHours} {
		if h != nil {
			s.MaintainerMaxHours = *h
			break
		}
	}
	var err error
	if s.Limits, err = mergeLimits(org.Isolation.Limits, proj.Isolation.Limits); err != nil {
		return Setup{}, err
	}
	if s.Keys, err = projectKeys(proj.Isolation.Keys); err != nil {
		return Setup{}, err
	}
	if s.WorkBranches, err = branches("repository.branches.work", pr.Branches.Work, or.Branches.Work); err != nil {
		return Setup{}, err
	}
	if s.QABranches, err = branches("repository.branches.qa", pr.Branches.QA, or.Branches.QA); err != nil {
		return Setup{}, err
	}
	if s.QAOrigin, err = qaOrigin(proj.Environments.QA.URL); err != nil {
		return Setup{}, err
	}
	switch s.AgentWorkspace {
	case "":
		s.AgentWorkspace = WorkspaceCheckout
	case WorkspaceOwnClone, WorkspaceCheckout:
	default:
		return Setup{}, fmt.Errorf("profile: isolation.agent_workspace %q: use %s or %s", s.AgentWorkspace, WorkspaceOwnClone, WorkspaceCheckout)
	}
	switch s.AgentAuth {
	case "":
		s.AgentAuth = AuthAPIKey
	case AuthSession, AuthAPIKey:
	default:
		return Setup{}, fmt.Errorf("profile: isolation.agent_auth %q: use %s or %s", s.AgentAuth, AuthSession, AuthAPIKey)
	}
	if s.AgentPermissionMode != "" && !slices.Contains(PermissionModes, s.AgentPermissionMode) {
		return Setup{}, fmt.Errorf("profile: isolation.agent_permission_mode %q: use one of %s", s.AgentPermissionMode, strings.Join(PermissionModes, ", "))
	}
	switch s.HostRole {
	case "", "specialist":
	default:
		return Setup{}, fmt.Errorf("profile: isolation.host_role %q: the only role for the host is specialist", s.HostRole)
	}
	return s, nil
}

// ProjectKey says where a key of the project goes.
type ProjectKey struct {
	Hosts []string `yaml:"hosts"`
	// Header is the header with the key (default Authorization).
	Header string `yaml:"header"`
}

var (
	keyNameRE   = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	keyHeaderRE = regexp.MustCompile(`^(authorization|[a-z0-9-]*(key|token|auth|secret)[a-z0-9-]*)$`)
)

// projectKeys checks isolation.keys. Whoever changes a key's hosts decides
// who receives it, so the names that hdf manages are not allowed.
func projectKeys(raw map[string]ProjectKey) (map[string]ProjectKey, error) {
	var out map[string]ProjectKey
	for name, k := range raw {
		bad := func(format string, a ...any) (map[string]ProjectKey, error) {
			return nil, fmt.Errorf("profile: isolation.keys: %s: %s", name, fmt.Sprintf(format, a...))
		}
		if !keyNameRE.MatchString(name) {
			return bad("use a variable name in capitals")
		}
		for _, p := range []string{"HDF_", "ANTHROPIC_", "CLAUDE_", "GIT_"} {
			if strings.HasPrefix(name, p) {
				return bad("names that start with %s are hdf's", p)
			}
		}
		if len(k.Hosts) == 0 {
			return bad("name its hosts")
		}
		// Servers repeat other headers in their answers, which the agent reads.
		header := strings.ToLower(firstStr(k.Header, "authorization"))
		if !keyHeaderRE.MatchString(header) {
			return bad("header %q is not one for a key, such as Authorization, api-key or X-Token", k.Header)
		}
		clean := ProjectKey{Header: header}
		for _, h := range k.Hosts {
			host, err := HostOf(h)
			if err != nil {
				return bad("%v", err)
			}
			clean.Hosts = append(clean.Hosts, host)
		}
		if out == nil {
			out = map[string]ProjectKey{}
		}
		out[name] = clean
	}
	return out, nil
}

// KeyNames are the names in Keys, in order.
func (s Setup) KeyNames() []string { return slices.Sorted(maps.Keys(s.Keys)) }

// qaOrigin is the origin of environments.qa.url. It must be https: the
// agent's browser sends the QA password there.
func qaOrigin(raw string) (string, error) {
	if raw == "" || raw == "REQUIRED" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		// The value is not repeated: it could hold a password.
		return "", errors.New("profile: environments.qa.url: use https://host, without a user or password")
	}
	// The browser compares origins without the default port.
	return "https://" + strings.TrimSuffix(strings.ToLower(u.Host), ":443"), nil
}

// branches reads a branch list that the profile gives as one string or a
// list of strings; the project value wins when it is set.
func branches(path string, proj, org any) ([]string, error) {
	v := proj
	if v == nil {
		v = org
	}
	switch t := v.(type) {
	case nil:
		return nil, nil
	case string:
		return []string{t}, nil
	case []any:
		out := make([]string, 0, len(t))
		for _, e := range t {
			s, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("profile: %s holds %v, which is not a branch name", path, e)
			}
			out = append(out, s)
		}
		return out, nil
	}
	return nil, fmt.Errorf("profile: %s must be a branch name or a list of them", path)
}

// scalar turns a YAML scalar into its text ("" for nil, lists and maps).
func scalar(v any) string {
	switch t := v.(type) {
	case nil, []any, map[string]any:
		return ""
	case string:
		return t
	default:
		return fmt.Sprint(t)
	}
}

func readYAML(path string, out any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("profile: %w", err)
	}
	if err := yaml.Unmarshal(b, out); err != nil {
		return fmt.Errorf("profile %s: %w", path, err)
	}
	return nil
}

func firstStr(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func firstBool(a, b *bool) bool {
	if a != nil {
		return *a
	}
	return b != nil && *b
}

// Secret returns a random hex string of n bytes.
func Secret(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// EnvFile is a KEY=value file. Order is kept; comments are kept at the top.
type EnvFile struct {
	Header []string
	Keys   []string
	Values map[string]string
}

// ReadEnv reads a KEY=value file. A missing file is an empty EnvFile.
func ReadEnv(path string) (*EnvFile, error) {
	e := &EnvFile{Values: map[string]string{}}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return e, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(strings.TrimSpace(line), "#") || strings.TrimSpace(line) == "" {
			if len(e.Keys) == 0 {
				e.Header = append(e.Header, line)
			}
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		e.Set(strings.TrimSpace(k), v)
	}
	return e, sc.Err()
}

// Set sets a key, keeping its position when it exists.
func (e *EnvFile) Set(k, v string) {
	if _, ok := e.Values[k]; !ok {
		e.Keys = append(e.Keys, k)
	}
	e.Values[k] = v
}

// Default sets a key only when it is missing or empty, and returns its value.
func (e *EnvFile) Default(k, v string) string {
	if cur, ok := e.Values[k]; ok && cur != "" {
		return cur
	}
	e.Set(k, v)
	return v
}

// Keep adds a key with an empty value when it is missing (a value for a person to fill).
func (e *EnvFile) Keep(k string) {
	if _, ok := e.Values[k]; !ok {
		e.Set(k, "")
	}
}

// Write saves the file with mode 0600.
func (e *EnvFile) Write(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	var b strings.Builder
	for _, h := range e.Header {
		b.WriteString(h + "\n")
	}
	for _, k := range e.Keys {
		b.WriteString(k + "=" + e.Values[k] + "\n")
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// SortedKeys returns the keys in name order (for stable output in tests).
func (e *EnvFile) SortedKeys() []string {
	k := append([]string(nil), e.Keys...)
	sort.Strings(k)
	return k
}

// RecordAgentAuth writes isolation.agent_auth into the project profile
// (hdf/profile.yml), keeping its comments and order: under an existing
// top-level isolation block, or in a new block at the end.
func RecordAgentAuth(projectDir, value string) error {
	if value != AuthSession && value != AuthAPIKey {
		return fmt.Errorf("agent auth %q: use %s or %s", value, AuthSession, AuthAPIKey)
	}
	return recordKey(projectDir, "isolation", "agent_auth", value, "how the agent's Claude Code signs in (hdf project init)",
		func(r rawSetup) bool { return r.Isolation.AgentAuth == value })
}

// recordKey adds `key: value` under a top-level block of hdf/profile.yml,
// keeping the rest of the file as it is. ok checks the result.
func recordKey(projectDir, block, key, value, note string, ok func(rawSetup) bool) error {
	path := filepath.Join(projectDir, "hdf", "profile.yml")
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("profile: %w", err)
	}
	comment := "  # " + note
	lines := strings.Split(string(b), "\n")
	at := -1
	for i, l := range lines {
		rest, found := strings.CutPrefix(l, block+":")
		if rest = strings.TrimSpace(rest); found && (rest == "" || strings.HasPrefix(rest, "#")) {
			at = i
			break
		}
	}
	var text string
	if at < 0 {
		text = strings.TrimRight(string(b), "\n") + "\n\n" + block + ":\n  " + key + ": " + value + comment + "\n"
	} else {
		indent := "  "
		for _, l := range lines[at+1:] {
			if t := strings.TrimLeft(l, " "); t != "" && !strings.HasPrefix(t, "#") {
				if n := len(l) - len(t); n > 0 {
					indent = l[:n]
				}
				break
			}
		}
		out := append([]string{}, lines[:at+1]...)
		out = append(out, indent+key+": "+value+comment)
		out = append(out, lines[at+1:]...)
		text = strings.Join(out, "\n")
	}
	var check rawSetup
	if err := yaml.Unmarshal([]byte(text), &check); err != nil || !ok(check) {
		return fmt.Errorf("%s: cannot add %s.%s on its own; add `%s: %s` under %s", path, block, key, key, value, block)
	}
	return os.WriteFile(path, []byte(text), 0o644)
}
