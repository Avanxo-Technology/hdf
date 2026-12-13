package pack

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Avanxo-Technology/hdf/cli/internal/config"
	"github.com/Avanxo-Technology/hdf/cli/tracker"
)

// keyHelp says where a person gets each key of the agent. The tracker's
// adapter explains its own token.
func keyHelp(k string, setup config.Setup, desc tracker.Description) string {
	switch k {
	case keyGitHub:
		repo := setup.Repo
		if repo == "" {
			repo = "the project's repository"
		}
		return "GitHub token of the agent: a fine-grained token with the organization as owner and access only to " + repo + ".\n" +
			"    Permissions: Contents and Pull requests read and write; Actions, Commit statuses and Metadata read.\n" +
			"    Create it at https://github.com/settings/personal-access-tokens/new. If you are not an admin of the\n" +
			"    organization, the request waits until an admin approves it."
	case desc.TokenEnv:
		return desc.TokenHelp
	case keyOAuth:
		return "Claude token of the agent (isolation.agent_auth: session). In another terminal run `claude setup-token`\n" +
			"    with the Claude account that works on this project: one token per project, revocable on its own.\n" +
			"    Enter skips it; then sign in inside the agent's container with: hdf agent login"
	case keyAPI:
		return "Anthropic Console key of this client's workspace (isolation.agent_auth: api_key)."
	}
	return ""
}

// askKeys asks at the terminal for the agent's keys in agentEnv: the empty
// ones, or every one with all (Enter keeps a value). With session it offers
// to remove an Anthropic key, which Claude Code would use instead of the
// subscription. It reports whether it changed the file.
func (g *Gosite) askKeys(agentEnv string, setup config.Setup, all bool) (bool, error) {
	if g.Ask == nil {
		return false, errors.New("hdf project keys asks at a terminal: run it in one, or edit " + agentEnv)
	}
	desc, err := describeTracker(setup)
	if err != nil {
		return false, err
	}
	env, err := config.ReadEnv(agentEnv)
	if err != nil {
		return false, err
	}
	changed := false
	for _, k := range agentKeys(setup.AgentAuth, desc.TokenEnv) {
		cur := strings.TrimSpace(env.Values[k])
		if cur != "" && !all {
			continue
		}
		g.say("%s\n    %s", k, keyHelp(k, setup, desc))
		prompt := "  paste it (Enter skips): "
		if cur != "" {
			prompt = "  paste a new one (Enter keeps the current one): "
		}
		v, err := g.Ask(prompt, true)
		if err != nil {
			return changed, err
		}
		if v = strings.TrimSpace(v); v != "" {
			env.Set(k, v)
			changed = true
			g.say("  %s saved", k)
		}
	}
	if setup.AgentAuth == config.AuthSession && strings.TrimSpace(env.Values[keyAPI]) != "" {
		g.say("%s is set, but the profile asks for a Claude subscription: Claude Code would use the key and bill the Console.", keyAPI)
		a, err := g.Ask("  remove it? [y/N]: ", false)
		if err != nil {
			return changed, err
		}
		if a = strings.ToLower(strings.TrimSpace(a)); a == "y" || a == "yes" || a == "s" || a == "si" || a == "sí" {
			env.Set(keyAPI, "")
			changed = true
			g.say("  %s removed", keyAPI)
		}
	}
	if !changed {
		return false, nil
	}
	return true, env.Write(agentEnv)
}

// KeysOptions are the flags of `hdf project keys`.
type KeysOptions struct {
	Dir  string
	Name string
	// All asks for every key, not only the empty ones.
	All bool
}

// Keys asks for the agent's keys of a project that is set up, then runs the
// readiness check.
func (g *Gosite) Keys(o KeysOptions) error {
	dir, err := filepath.Abs(o.Dir)
	if err != nil {
		return err
	}
	name, err := ProjectName(dir, o.Name)
	if err != nil {
		return err
	}
	agentEnv := filepath.Join(config.ProjectDir(name), "agent.env")
	if _, err := config.ReadEnv(agentEnv); err != nil {
		return err
	}
	setup, err := config.LoadSetup(dir)
	if err != nil {
		return err
	}
	if setupName(dir) == "" {
		return fmt.Errorf("%s is not set up: run hdf project init first", name)
	}
	if _, err := g.askKeys(agentEnv, setup, o.All); err != nil {
		return err
	}
	if err := Check(dir); err != nil {
		return err
	}
	g.say("the agent environment is ready: hdf agent up")
	return nil
}
