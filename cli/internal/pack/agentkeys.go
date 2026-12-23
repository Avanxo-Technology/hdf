package pack

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
	"github.com/Avanxo-Technology/hdf/cli/tracker"
)

// The agent's keys stay out of its container: it gets a placeholder for each,
// and the hdf-keys container (agent/keys/keys.py) puts the key in, only for
// the hosts of that key.

// placeholderPrefix must match PREFIX in agent/keys/keys.py.
const placeholderPrefix = "hdf-placeholder-"

// claudeHost is where Claude Code sends its key.
const claudeHost = "api.anthropic.com"

// claudeCheckHost is a host that Claude Code asks for at an interactive start,
// without a key. It goes through hdf-keys too, so that no address of
// Anthropic is open for another account.
const claudeCheckHost = "platform.claude.com"

// credentialHeaders are where clients put a key.
var credentialHeaders = []string{"authorization", "x-api-key", "private-token"}

// KeysProgram is the program of the hdf-keys container. hdf writes it for each
// environment outside the checkout, where no agent can change it.
func KeysProgram() []byte {
	b, _ := agentFS.ReadFile(keysProgram)
	return b
}

const keysProgram = "agent/keys/keys.py"

// KeyRule says where one key goes.
type KeyRule struct {
	Name  string   `json:"name"`
	Hosts []string `json:"hosts"`
	// Headers are the only ones where the placeholder becomes the key: a
	// server repeats others in its answer, which the agent reads.
	Headers []string `json:"headers"`
	// Strict hosts refuse every other credential, so the agent cannot use
	// somebody else's account there.
	Strict bool `json:"strict"`
	// User replaces the user of Basic credentials.
	User string `json:"user,omitempty"`
	// Pair says that the key is user:password.
	Pair bool `json:"pair,omitempty"`
}

// AgentKeys is what an environment needs to use the agent's keys.
type AgentKeys struct {
	Rules []KeyRule
	// Env is the agent's variables: placeholders and its commit identity.
	Env *config.EnvFile
}

// JSON is the rules for the hdf-keys container. It holds no key.
func (k AgentKeys) JSON() string {
	b, _ := json.Marshal(k.Rules)
	return string(b)
}

// Hosts are the hosts that the agent reaches through hdf-keys.
func (k AgentKeys) Hosts() []string {
	var out []string
	for _, r := range k.Rules {
		out = append(out, r.Hosts...)
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// ReadAgentKeys reads the agent's keys file (agent.env) for an environment.
func ReadAgentKeys(path string, setup config.Setup) (AgentKeys, error) {
	desc, err := describeTracker(setup)
	if err != nil {
		return AgentKeys{}, err
	}
	forge, err := forgeOf(setup.Forge)
	if err != nil {
		return AgentKeys{}, err
	}
	env, err := config.ReadEnv(path)
	if err != nil {
		return AgentKeys{}, err
	}
	keys := AgentKeys{Env: &config.EnvFile{Values: map[string]string{}, Header: []string{"# Written by hdf for one environment: placeholders, no key."}}}
	for _, r := range keyRules(setup, forge, desc) {
		if strings.TrimSpace(env.Values[r.Name]) == "" {
			continue
		}
		keys.Rules = append(keys.Rules, r)
		p := placeholderPrefix + r.Name
		if r.Pair {
			p += ":" + p
		}
		keys.Env.Set(r.Name, p)
	}
	for _, k := range gitIdentity {
		if v := env.Values[k]; v != "" {
			keys.Env.Set(k, v)
		}
	}
	return keys, nil
}

// gitIdentity are the variables of agent.env that are not keys.
var gitIdentity = []string{"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"}

func keyRules(setup config.Setup, forge Forge, desc tracker.Description) []KeyRule {
	claude := keyAPI
	if setup.AgentAuth == config.AuthSession {
		claude = keyOAuth
	}
	rules := []KeyRule{
		{Name: claude, Hosts: []string{claudeHost, claudeCheckHost}, Headers: credentialHeaders, Strict: true},
		{Name: forge.TokenEnv, Hosts: forge.KeyHosts, Headers: credentialHeaders, Strict: true, User: forge.BasicUser},
	}
	if desc.TokenEnv != "" {
		rules = append(rules, KeyRule{Name: desc.TokenEnv, Hosts: desc.Hosts, Headers: credentialHeaders, Strict: true})
	}
	if setup.QAOrigin != "" {
		rules = append(rules, KeyRule{Name: keyQA, Hosts: []string{strings.TrimPrefix(setup.QAOrigin, "https://")}, Headers: []string{"authorization"}, Pair: true})
	}
	for _, name := range setup.KeyNames() {
		rules = append(rules, KeyRule{Name: name, Hosts: setup.Keys[name].Hosts, Headers: []string{setup.Keys[name].Header}})
	}
	return rules
}

// keyProblems are the reasons why a value of agent.env cannot reach the
// agent's requests.
func keyProblems(agent *config.EnvFile, setup config.Setup, forge Forge, desc tracker.Description, hosts config.Hosts) []string {
	var out []string
	known := append([]string{keyAPI, keyOAuth, keyQA}, gitIdentity...)
	known = append(known, agentKeys(setup, forge, desc)...)
	for _, k := range agent.SortedKeys() {
		if strings.TrimSpace(agent.Values[k]) != "" && !slices.Contains(known, k) {
			out = append(out, fmt.Sprintf("agent.env has %s, but no host for it: add it to isolation.keys in hdf/profile.yml (docs/keys.md), or remove it. A value that is not a key goes in x-hdf-agent.environment of %s", k, agentCompose))
		}
	}
	if strings.TrimSpace(agent.Values[keyQA]) != "" {
		if setup.QAOrigin == "" {
			out = append(out, keyQA+" is set, but the profile has no environments.qa.url to send it to")
		} else if strings.Contains(strings.TrimPrefix(setup.QAOrigin, "https://"), ":") {
			out = append(out, keyQA+" goes only to a QA site on the https port (443): environments.qa.url has another port")
		}
	}
	port := false
	if raw := setup.TrackerConfig["url"]; raw != "" {
		u, err := url.Parse(raw)
		port = err != nil || u.Scheme != "https" || u.Port() != "" && u.Port() != "443"
	}
	for _, h := range desc.Hosts {
		port = port || strings.Contains(h, ":")
	}
	if port && desc.TokenEnv != "" {
		out = append(out, desc.TokenEnv+" goes only to a tracker on https, port 443: the profile's tracker has another scheme or port")
	}
	for _, name := range setup.KeyNames() {
		if slices.Contains([]string{forge.TokenEnv, desc.TokenEnv, keyQA}, name) {
			out = append(out, fmt.Sprintf("isolation.keys: hdf already decides where %s goes; remove it there", name))
		}
		for _, h := range setup.Keys[name].Hosts {
			if !slices.Contains(hosts.Project, h) && !slices.Contains(hosts.Org, h) {
				out = append(out, fmt.Sprintf("isolation.keys: %s goes to %s, which the agent may not reach: hdf firewall add %s", name, h, h))
			}
		}
	}
	return out
}
