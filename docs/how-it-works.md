# How it works

This page explains the parts of `hdf` and how they work together. The
reference for each command and flag is `../cli/README.md`.

## The parts

| Part | What it is | Where it runs |
| --- | --- | --- |
| `hdf` CLI | one Go program: machine setup, project setup, agent containers, task state, live view | the specialist's machine, and inside each agent container |
| HDF core plugin (`hdf`) | the HDF rules, the Planner/Generator/Evaluator agents, the guard hook and the profile checks, from [Guarapo/hdf-claude](https://github.com/Guarapo/hdf-claude) | Claude Code |
| `hdf-tools` plugin | hooks that tie Claude Code to `hdf`: task brief, task guard, activity for `hdf watch`, and the `hdf-plan` skill | Claude Code |
| Organization pack | a git repository of one organization: its profile, its Claude Code plugin and its tracker adapter | installed by `hdf org add` |
| Tracker adapter | a program `hdf-tracker-<name>` that is the only way `hdf` reaches a tracker | started by `hdf` for each call |
| Agent container | Docker container where an agent (generator, evaluator or planner) runs Claude Code | the specialist's machine |

```
 specialist's machine
 ┌──────────────────────────────────────────────────────────────────────┐
 │ Claude Code (read-only for code)    hdf CLI         ~/.config/hdf    │
 │  plugins: hdf, hdf-tools, org  ──>  task, watch ──> bin/ plugins/    │
 │                                     project, agent  adapters/ orgs/  │
 │                                          │                           │
 │                                          v                           │
 │                         hdf-tracker-<name> ──> tracker (tasks, notes)│
 │                                                                      │
 │  agent container (one per role)                                      │
 │   Claude Code + plugins (read-only) + hdf + adapter (read-only)      │
 │   firewall: only the hosts it needs                                  │
 └──────────────────────────────────────────────────────────────────────┘
```

## What is installed where

`make install` (in `cli/`) and `hdf org add` put everything in
`~/.config/hdf` (`HDF_CONFIG_DIR` changes it):

| Path | Put there by | Contents |
| --- | --- | --- |
| `bin/` | `make install` | `hdf` for this machine and for Linux arm64 and amd64 (the containers use the Linux ones) |
| `plugins/` | `make install`, then `hdf org add` | the HDF core at the pinned commit, `hdf-tools`, then each pack's plugins. Containers mount it read-only |
| `adapters/<os>-<arch>/` | `make install`, then `hdf org add` | `hdf-tracker-plane` and each pack's adapters, built for this machine and the Linux of the containers |
| `orgs/<name>/` | `hdf org add` | the pack's clone, and `<name>.json` with what it installed |
| `source` | `make install` | the folder of the CLI's Go module; packs build their adapters against it |
| `projects/<project>/` | `hdf project init` | the agent's keys (`agent.env`, mode 0600), its port and its own clone |
| `env/<project>.env` | `hdf project init --move-env` | the developer's `.env`, moved out of the project folder |
| `engine` | `hdf engine`, `hdf engine use` | this machine's container engine |
| `state/` | `hdf task use` | the task chosen in each project |

`make install` replaces `plugins/` and `adapters/` as a whole, then installs
every pack again (`hdf org sync`). Run it after each `git pull`.

## Profiles

HDF rules come in three levels. Each one can only be stricter than the one
above it:

1. the HDF core (`core/RULES.md` in the core plugin);
2. the organization profile: `profile/org-profile.yml` in the organization's
   plugin, copied to each project as `hdf/org-profile.yml`;
3. the project profile: `hdf/profile.yml` in the project.

`hdf` reads both files in the project. The keys it uses:

| Key | Used for |
| --- | --- |
| `workflow.tracker_adapter` | which adapter runs: `hdf-tracker-<value>` |
| `workflow.tracker_project_id`, `tracker_host`, `tracker_options` | the adapter's configuration |
| `workflow.states` | the tracker status of each HDF state |
| `workflow.timezone` | dates in `hdf task show` and `hdf watch` |
| `telemetry.sink`, `telemetry.marker` | where notes go (`<adapter>-internal-notes`) and their marker |
| `isolation.*` | the agent's workspace, the limits of an environment, the role of the host's sessions, how the agent signs in to Claude, and the hosts it may reach (`network_allowlist`: [The agent's firewall](firewall.md)) |
| `hdf engine` (machine, not profile) | the container engine on this machine: the one in `PATH`, or the one chosen with `hdf engine use` (`HDF_ENGINE` for one shell) |
| `repository.*` | the forge (`repository.forge`, default `github`), the agent's repository, branches and git author |

## A task, from start to end

The HDF state of each task lives in **internal notes** on the tracker task.
Trackers have few statuses and no fields for HDF states, HP or attempts, so
`hdf` writes one note per transition and reads all of them back to compute
the state.

1. The specialist plans the task in Claude Code (`/hdf-tools:hdf-plan
   TICKET`): description, criteria, DRIVE ratings and HP. `hdf task move
   --fn specialist ... TICKET ready` writes the note and moves the tracker
   status.
2. `hdf agent run --task TICKET --handoff` creates an environment for the
   generator and starts a headless session in it, with its log in
   `.hdf/environments/<id>/runs/`. Its hooks
   brief Claude on the task and block every tool until a task is chosen.
3. The generator works on a branch of its own clone, moves the task to
   `executing`, opens the pull request and leaves the task in `executing`.
4. The handoff starts the evaluator, in a new environment, after the
   generator's is destroyed. It
   moves the task to `evaluating`, checks the work and records `hdf task
   verdict --result pass|fail` with its findings. A pass moves the task to
   `awaiting_review`; on a fail the next run of the generator reads the
   findings in `hdf task show` and reworks.
5. The specialist reviews it and moves it through `internal_acceptance`,
   `delivery`, `verdict` and `closure`. An internal task (marked `--internal`
   at ready) goes from `delivery` to `closure`, with no client verdict.

Each note carries who wrote it. `hdf task move --fn specialist` refuses a bot
token: only a person writes as the specialist. In a container, `--fn` must
match the container's role, which root records at start.

The agent never approves, merges or deploys. The specialist approves each
integration and deploy outside the agent's session, and records it by hand as
a release note (`plugins/hdf-tools/telemetry/EVENTS.md`).

`hdf watch` shows the open tasks, their HDF steps and what each agent does,
from the notes and from the activity the `hdf-tools` hooks write in
`.hdf/environments/<id>/activity/`.

## Trackers and adapters

`hdf` does not speak to any tracker itself. For each call it starts the
adapter named by the profile, writes one JSON request to its stdin and reads
one JSON answer (protocol `hdf-tracker/v1`). The operations are `describe`,
`whoami`, `tasks`, `find`, `notes`, `add_note` and `set_status`.

- The adapter gets only `PATH`, `HOME`, the proxy and certificate variables,
  and the one token variable it names in `describe`. Other secrets in the
  environment do not reach it.
- `describe` also names the tracker's hosts (the agent's firewall lets them
  through) and the status changes the tracker allows.
- An adapter must refuse to write a note it cannot keep internal: tracker
  comments can reach the client.

Adapters in Go use the `tracker` package of this repository (`tracker.Serve`,
the `tracker.Tracker` interface) and pass `trackertest.Contract`. This
repository brings the Plane adapter; organizations bring others in their pack
([Organization packs](org-packs.md)).

## Organization packs

A pack lets an organization keep its profile, plugin and tracker adapter in a
repository of its own, private if it wants. `hdf org add <repo>` clones it
with the person's git credentials, so only people with access can install it.
See [Organization packs](org-packs.md).

## The agent container

`hdf project init` writes the project's `.devcontainer/` and this machine's
part of the agent's setup (port, keys). `hdf agent up` and `hdf agent run`
create a new environment each time, and hdf destroys it at the end
([The agent's environments](https://github.com/Avanxo-Technology/hdf/blob/main/cli/README.md#the-agents-environments)).
In the container:

- the agent runs as the user `agente`, with no sudo and `no-new-privileges`;
- a firewall, set by root at start, allows only Anthropic, the forge, the
  tracker's hosts, the project's services and the hosts the profiles name
  ([The agent's firewall](firewall.md));
- it has placeholders in place of its keys; the `hdf-keys` container adds each
  key to the requests for its hosts
  ([Keys](keys.md#how-the-agent-uses-its-keys));
- the plugins and adapters are mounted read-only from `~/.config/hdf`;
- the agent reaches the tracker only through `hdf task`; it gets no tracker
  MCP server, which could post public comments;
- `hdf-claude` starts Claude Code with the plugins and the Playwright MCP
  server; plain `claude` does not load them.

## Security, in short

- Keys live in `~/.config/hdf/projects/<project>/agent.env` (0600) and never
  in git. `hdf` asks for them with hidden input and never prints them.
- The specialist's own Claude sessions are read-only for code and
  infrastructure when the profile says so (HDF rule 19): the agents write the
  code, in their containers.
- `hdf org add` and `hdf org update` build and run code from the pack's
  repository: add only packs you trust.
