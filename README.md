# hdf

HDF ([guarapo.org](https://guarapo.org), framework v0.10.4) for Claude Code and
for any organization: the `hdf` CLI, a Claude Code marketplace with the HDF core
and `hdf-tools`, and the agent environment. Each organization brings its own
profile, plugins and tracker adapter in an **organization pack**, a git
repository of its own that the CLI installs (`hdf org add`).

| Part | Where | What |
| --- | --- | --- |
| `hdf` CLI | `cli/` | shared agent infrastructure, `hdf project init`, the agent container, `hdf task` (task state machine in the tracker), `hdf watch`, `hdf org`, `hdf doctor` |
| `hdf` plugin | [Guarapo/hdf-claude](https://github.com/Guarapo/hdf-claude), pinned by commit SHA | HDF core: rules, agents, guard hook, checks |
| `hdf-tools` plugin | `plugins/hdf-tools` | task brief and task guard hooks, agent activity for `hdf watch`, the `hdf-plan` skill, the telemetry format. Depends on `hdf` |
| Plane adapter | `cli/cmd/hdf-tracker-plane` | tracker adapter for Plane (protocol `hdf-tracker/v1`) |

Precedence (HDF): Core > organization profile (the organization's pack) >
project profile (`hdf/profile.yml` in each project). A project can only be
stricter.

Documentation site: https://avanxo-technology.github.io/hdf/

Start here:

- [How it works](docs/how-it-works.md): the parts, what goes where, a task
  from start to end, trackers and the agent container.
- [New machine](docs/new-machine.md): install `hdf` and your organization's
  pack.
- [Organization packs](docs/org-packs.md): make a pack for your organization.
- [All guides](docs/README.md) and the [CLI reference](cli/README.md).

## Organization packs

A pack is a git repository with:

- `hdf-org.yml`: the pack's name, its Claude Code marketplace and its tracker
  adapters;
- `.claude-plugin/marketplace.json`: a marketplace that lists the HDF core and
  `hdf-tools` (pinned) and the organization's plugin, which carries the
  organization profile (`profile/org-profile.yml`) and its skills;
- `adapters/<name>`: a Go module per tracker adapter (`hdf-tracker-<name>`),
  built against this repository's `cli/tracker` package.

```
hdf org add <owner>/<repo>      # or any git URL: you need read access to it
hdf org update                  # new commits of every pack
hdf org list | remove NAME
```

`hdf org add` clones the pack into `~/.config/hdf/orgs/<name>`, stages its
plugins for the agent container and builds its adapters for this machine and
the agent's Linux. A private pack installs only for people with access to its
repository. In Claude Code, each person installs the organization's plugin from
the pack's marketplace (its own guide says how).

## Install

```
curl -fsSL https://raw.githubusercontent.com/Avanxo-Technology/hdf/main/install.sh | sh
```

No Go needed: it installs the latest release (macOS and Linux, arm64 and
amd64). Then `hdf org add` and the organization's plugin in Claude Code
(`docs/new-machine.md`). `hdf doctor` says what is missing. From the source:
`make install` in `cli/` (Go).

A tag `vX.Y.Z` publishes a release (`.github/workflows/release.yml`,
`cli/scripts/release.sh`).

## Set up the agent of a project

Run `hdf project init` in the project (see `cli/README.md`). It follows the
profile: for example, the agent gets a clone of its own, and Claude sessions on
the developer's machine run as the specialist, read-only for code and
infrastructure (core rule 19). Init succeeds only when the agent can start: the
project profile names the agent's branches, and the agent has its keys and its
Claude access (`isolation.agent_auth`: `session` for a Claude subscription,
`api_key` for a Console key). `hdf project check` says what is missing, and
`hdf agent up` runs it before it starts.

## Plan a task

From the project root, in a Claude Code session started from a shell that
exports your own tracker token and has `~/.config/hdf/bin` in `PATH`, run
`/hdf-tools:hdf-plan TICKET`, or ask Claude to plan the task. Claude opens
planning, proposes the description, acceptance criteria and DRIVE ratings, and
computes HP. The specialist approves each step; Claude then moves the task to
ready with `hdf task move`.

## Updating the HDF core

Change the `sha` of `hdf` in `.claude-plugin/marketplace.json` to a reviewed
commit of `Guarapo/hdf-claude`, in a PR. Organization packs pin the core in
their own marketplace: they move to the same commit, and their profile targets
the same HDF version (`meta.hdf_version`).

## Release

The agent never approves, merges or deploys (HDF v0.10.4, core rules 5 to 7).
The specialist, or the substitute recorded in the project profile, approves
each integration into the main branch and each deploy personally in a protected
control, outside the agent's session. A protected mechanism then executes it.

## Agent devcontainer

`hdf project init` writes the agent's `.devcontainer/` (one place:
`cli/internal/pack/agent/`). The base image has Claude Code (pinned), the
forge's tool, Chromium, jq and yq (checksum-verified); the project adds its
own tools and services in `hdf/agent/` ([Agent files](docs/agent-files.md)). At start, `hdf-entrypoint.sh` runs
as root once: it limits outbound traffic to `base-allowlist.txt`, the forge's
and the tracker's hosts, the project's services and the profiles' hosts
(`.devcontainer/allowlist.txt`, which hdf writes from the profiles and the
container mounts read-only; `hdf firewall add` changes it), through a local
DNS that adds each address it resolves. Then it drops to the unprivileged user `agente`, who has no sudo and
runs with `no-new-privileges`, so it cannot change the firewall. See
`cli/README.md`.

## Task telemetry

Trackers have no fields for the HDF state, HP and attempts, so the agent
records each task's HDF state machine in internal notes on the tracker task,
through the tracker's adapter. Format, valid transitions and the agent's rules:
`plugins/hdf-tools/telemetry/EVENTS.md`. The agent needs its own bot identity
in the tracker.
