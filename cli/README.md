# hdf CLI

Sets up agent environments for HDF projects and keeps the HDF state machine of
tracker tasks in internal notes (`../plugins/hdf-tools/telemetry/EVENTS.md`).
The CLI reaches the tracker only through an adapter (see Trackers).

## Install

Without Go, from the latest release (macOS and Linux, arm64 and amd64):

```
curl -fsSL https://raw.githubusercontent.com/Avanxo-Technology/hdf/main/install.sh | sh
export PATH="$HOME/.config/hdf/bin:$PATH"
hdf org add <owner>/<repo>   # your organization's pack
```

`install.sh` checks the archive against the release's `checksums.txt`, puts
`bin/`, `adapters/` and `plugins/` into `~/.config/hdf` (the rest of that
folder stays), and runs `hdf org sync`; when that fails, the previous files
come back. `HDF_VERSION=vX.Y.Z` picks a release. A tag `vX.Y.Z` publishes one
(`.github/workflows/release.yml` runs `scripts/release.sh`).

From the source:

```
cd cli
make install                 # hdf and the Linux binaries into ~/.config/hdf/bin,
                             # the HDF plugins into ~/.config/hdf/plugins,
                             # the tracker adapters into ~/.config/hdf/adapters
export PATH="$HOME/.config/hdf/bin:$PATH"
hdf org add <owner>/<repo>   # your organization's pack
```

Needs Go (see `go.mod`), a container engine, git and python3.

`make install` also puts the plugins of this repository's marketplace in
`~/.config/hdf/plugins`: `hdf-tools` and the HDF core at the commit
`.claude-plugin/marketplace.json` pins. Agent containers mount that folder
read-only. It records this folder in `~/.config/hdf/source`, then installs the
organization packs again (`hdf org sync`). Run `make install` again after
updating this repository.

## Organization packs

```
hdf org add <owner>/<repo> | <git URL> | <local folder>
hdf org update [NAME]               # git pull --ff-only, then install again
hdf org list
hdf org remove NAME
hdf org sync                        # install every pack again from its clone (install.sh and make install run it)
hdf org dist [--dir .] [--source CLI] OUT   # build a pack's adapters for its hdf-dist branch (the pack's CI)
```

A pack is a git repository with `hdf-org.yml` at its root:

```yaml
name: acme                          # lowercase letters, digits and dashes
marketplace: .claude-plugin/marketplace.json   # the default
adapters: [adapters/jira]           # Go modules; each builds hdf-tracker-<folder>
```

`add` clones it into `~/.config/hdf/orgs/<name>` with your git credentials
(owner/repo means GitHub over HTTPS). It copies each plugin of the pack's
marketplace with a relative source (`./plugins/x`) to `~/.config/hdf/plugins`;
a plugin with a remote source (the HDF core, `hdf-tools`) must be there already
from `install.sh` or `make install`, which wins. Each adapter comes from the
pack's `hdf-dist` branch when that branch was built from the adapter's folder
in the pack's last commit (see [Organization packs](../docs/org-packs.md)).
Else `add` builds it for this machine and Linux arm64 and amd64 with a
`go.work` that uses this CLI's module (recorded by `make install`), so the
adapter's `go.mod` requires `github.com/Avanxo-Technology/hdf/cli v0.0.0`
with no `replace`. When `update` cannot install the new commit, it goes back
to the previous one. An adapter name that the CLI or another pack brings
is refused. A pack that does not install leaves nothing behind.

`add` and `update` build and run code from the pack's repository on this
machine: add only packs you trust.

## Doctor

```
hdf doctor [--dir .]
```

Checks this machine for HDF: `hdf` in `PATH` from `~/.config/hdf/bin`,
Claude Code, the container engine and the Linux build of `hdf` for its architecture, the
plugins and tracker adapters that `make install` puts in `~/.config/hdf`, an
organization pack (`hdf org add`), and
that Claude Code has those plugins installed and enabled. In a project with
HDF profiles it also checks the tracker adapter, the person's own tracker
token in the shell, and `hdf project check`. Each failing check prints a `FIX`
line; the command exits 1 when any check fails. It changes nothing.

## Container engine

```
hdf engine              # the engine of this machine, what runs it, what is in PATH
hdf engine use NAME     # choose another
```

The container engine belongs to the machine, never to a project: the files
in git (`hdf/agent/`, `.devcontainer/`) work with any engine hdf supports,
so people with different engines work on the same project. hdf picks it in
this order:

1. `HDF_ENGINE`, for one shell;
2. the engine kept in `~/.config/hdf/engine` (`hdf engine use`);
3. the only supported engine in `PATH`, which hdf keeps;
4. with several in `PATH`, the answer at the terminal, which hdf keeps.
   Without a terminal hdf stops and says to run `hdf engine use`.

`install.sh` and `make install` run `hdf engine`: they say which engine they
found, and never stop the install when there is none. `hdf doctor` shows the
engine, what runs it (Docker Desktop, OrbStack, a Linux host) and where the
choice came from.

hdf supports an engine by its command, not by its product:

| Name | Command | Compose | Products |
| --- | --- | --- | --- |
| `docker` | `docker` | `docker compose` | Docker Desktop, OrbStack, Colima, Docker Engine. Tested: Docker Desktop on macOS, Docker Engine on Linux (CI) |

Changing the engine does not move the agents' images and volumes: the next
`hdf agent up` builds the images again, and the Claude login of
`hdf agent login` is not there. End the project's environment before the
change (`hdf agent down`).

A new engine is one entry in `engines` (`cli/internal/engine/engine.go`):
its command, its compose, the `info` formats for its version, architecture
and product, what gives the command, and how a person starts it. The agent's firewall needs
`NET_ADMIN` and `NET_RAW` in the container: test them with `cli/test/e2e.sh`
before adding an engine.

## Projects

```
hdf project init   [--dir .] [--move-env] [--no-branch] [--app-port N]
                  [--agent-auth session|api_key] [--name NAME [--rename]]
hdf project check  [--dir .]
hdf project keys   [--dir .] [--all]
hdf project seed   [--dir .] [ARG...]
hdf project remove [--dir .] [--drop-data] [--restore-env] [--drop-work]
```

`hdf project` sets up the agent environment of any project. The project says
what its agent needs in `hdf/agent/`, files it writes and commits (see
[Agent files](../docs/agent-files.md)):

| File | | |
| --- | --- | --- |
| `hdf/agent/Dockerfile` | required | the project's tools on top of hdf's base image; its last `FROM` is `${HDF_AGENT_BASE}`, with `ARG HDF_AGENT_BASE` before the first `FROM` |
| `hdf/agent/compose.yml` | optional | the project's services (database, cache, CMS) and, under `x-hdf-agent`, the agent's port, environment, volumes, the services it waits for, and a `prepare` command |
| `hdf/agent/seed` | optional | an executable script that `hdf project seed` runs on this machine to load test data |

hdf writes everything else in `.devcontainer/`: the base image (firewall,
Claude Code, the forge's tool, Chromium, the plugins) and the agent service.
The project's services run in the same compose project as the agent, one per
environment, on its own network: each environment has its own databases, and
nothing is shared between projects.

The core guard keeps the agent from changing `hdf/agent/`: a person changes
those files, and `init` writes `.devcontainer/` again.

The project name comes from `--name`, else from the name the checkout is
already set up with, else from `meta.name` in `hdf/profile.yml`, else from the
folder. `init` prefers `meta.name` over the checkout's name: when they differ
it stops, because a new name makes a new agent stack (volumes, port, and the
Claude login in the container's volume). `--rename` moves to the new name and
copies the agent's keys; the old stack stays until
`hdf project remove --name OLD`.

`init`:

1. Checks the folder is a git repository and reads `hdf/agent/`. It stops on
   a missing Dockerfile or a `compose.yml` hdf does not accept (see Agent
   files). When the project profile has no `isolation.agent_auth`, records
   it there: the `--agent-auth` flag, else the answer at the terminal, else
   the organization's value. Commit `hdf/profile.yml` with the other files.
2. `.env` in the folder: refuses unless `--move-env`. With it, `.env` moves to
   `~/.config/hdf/env/<project>.env` and a link takes its place. Compose on
   the developer's machine follows the link; inside the agent container it
   leads nowhere.
3. On `main` or `development`, switches to `feature/hdf-agent`.
4. Writes the agent's keys file, `~/.config/hdf/projects/<project>/agent.env`
   (0600).
5. When `x-hdf-agent.port` is set, picks a free local port (from 8014),
   different from other hdf projects.
6. Leaves the agent's workspace to `hdf agent up` and `hdf agent run`: with
   `isolation.agent_workspace: own_clone`, each environment gets a new clone
   of the checkout, with its `origin` at the same remote. The agent never sees
   the developer's worktrees. With `checkout` the agent works in the
   developer's checkout, which is not new for each environment.
7. With `isolation.host_role: specialist` (it needs `own_clone`), writes
   `HDF_AGENT_ROLE=specialist` into the checkout's `.claude/settings.local.json`.
   Claude sessions on this machine then run as the specialist: the core guard
   keeps them read-only for code and infrastructure (rule 19), and
   `hdf task move` there writes only as the specialist.
8. Writes `.devcontainer/` (`base/` with the base image, `compose.yml`,
   and `allowlist.txt` with the profiles' hosts). The files are hdf's: a file
   that differs is replaced, and the `devcontainer.json` of an earlier hdf is
   removed.
9. Writes `.devcontainer/.env` (port, paths and the base image tag of this
   machine) and makes git ignore it, `.hdf/` (activity and screenshots,
   shared with the container) and `.claude/settings.local.json`.
10. Runs `hdf project check`. At a terminal it first asks for the agent's keys
    that are still empty (`hdf project keys`). Init succeeds only when the
    agent can start.

Running `init` again keeps the keys and the port.

`check` lists what keeps the agent from starting, and `hdf agent up` runs it
before it starts the container:

- `hdf/agent/` is valid, and `.devcontainer/` is what hdf generates for it
  and the profile (else: run `init` and commit the files);
- the profile names the agent's branches (`repository.branches.work` and `.qa` are
  not `REQUIRED`; a value can be a pattern such as `feature/*`; a profile
  with the old `github` block fails: move it to `repository`);
- hdf knows the forge (`repository.forge`, default `github`; see Forges);
- the tracker's adapter is installed, and `.devcontainer/.env` gives the
  container the adapter and the tracker's hosts it names (`HDF_ADAPTERS`,
  `HDF_TRACKER_HOSTS`; a profile that changes the tracker needs `init` again);
- `agent.env` has the agent's keys: the forge's token (`GH_TOKEN` on GitHub), the tracker's token (its
  adapter names it, such as `HDF_PLANE_TOKEN`), and the
  Claude access that `isolation.agent_auth` asks for:
  - `session`: a Claude subscription. Either `CLAUDE_CODE_OAUTH_TOKEN` (from
    `claude setup-token`, one per project) or a login inside the container
    (`hdf agent login`, kept in the stack's `claude` volume). An
    `ANTHROPIC_API_KEY` fails the check: Claude Code would use it instead of
    the subscription and bill the Console.
  - `api_key`: `ANTHROPIC_API_KEY` of the client's Console workspace;
- the profiles set the limits of an environment (`isolation.limits`; see The
  agent's environments);
- the host's sessions have the role the profile asks for.

`hdf project keys` asks at the terminal for the keys that are still empty
(`--all` for every key; Enter keeps a value), says where each one comes from,
and never prints them:

- the forge's token. `GH_TOKEN` on GitHub: a fine-grained token, made by the person who sets up the
  project, with the organization as owner and access only to the project's
  repository. When that person is not an organization admin, an admin
  approves the request.
- the tracker's token: its adapter says where it comes from (often the
  project's agent bot, which only a tracker administrator creates).
- `CLAUDE_CODE_OAUTH_TOKEN` (`session`) or `ANTHROPIC_API_KEY` (`api_key`).

With `session`, when `agent.env` still has an `ANTHROPIC_API_KEY`, it offers
to remove it. Without a terminal, edit
`~/.config/hdf/projects/<project>/agent.env` and run `hdf project check`.

`seed` runs `hdf/agent/seed` on this machine with its arguments. The script
gets `HDF_PROJECT`, `HDF_COMPOSE_FILE` (the stack's compose file),
`HDF_ENGINE` (the engine's command, such as `docker`), `HDF_WORKSPACE` and
`COMPOSE_PROJECT_NAME`. It needs a running environment (`hdf agent up`);
`hdf agent run --seed` and `hdf agent up --seed` run it, without arguments, in
each new one.

`remove` deletes the project's settings. It stops while an agent environment
exists (`hdf agent down` ends it). The volumes that an earlier hdf kept for
the project (its databases) and the Claude login stay unless `--drop-data`.
It deletes the clone of an earlier hdf too, and stops when that clone has
uncommitted changes or commits on no remote branch, unless `--drop-work`.

### Forges

`repository.forge` names where the code is hosted. The forge gives the agent
its token, the hosts its firewall lets through, and the image steps that
install its tool and give git its credentials (HTTPS with the token: the
agent has no SSH key). The base image tag starts with the forge
(`hdf-agent-base:github-<hash>`).

| Forge | Token | Tool | Hosts |
| --- | --- | --- | --- |
| `github` | `GH_TOKEN` | `gh` | `github.com`, `api.github.com`, `codeload.github.com`, `objects.githubusercontent.com` |

A new forge is one entry in `forges` (`cli/internal/pack/forge.go`); CI builds
the base image of every entry. What the agent may do on the forge (no merge,
no approval) is the HDF core's guard: it covers `gh` and `glab`.

## Firewall

```
hdf firewall list [--dir .]          # every host the agent may reach, and where it comes from
hdf firewall add URL [--dir .]       # the URL's host, in isolation.network_allowlist of hdf/profile.yml
hdf firewall remove HOST [--dir .]
```

The organization decides in its profile which hosts its projects may add:
`hdf firewall add` refuses a host that equals or matches none of the
organization's `isolation.network_allowlist` (`*` = any characters), as the
HDF core's `check-profile` does. An organization without that key lets
projects add any host. See [The agent's firewall](../docs/firewall.md).

hdf writes the profiles' exact hosts (`isolation.network_allowlist` and
`data.authorized_destinations` of both profiles; patterns open nothing) to
`.devcontainer/allowlist.txt`, which the container mounts read-only: the
entrypoint never reads the profiles in the agent's workspace, where the
agent can write. `hdf project check` fails while the file does not match the
profiles. `add` and `remove` refuse in a Claude session (`HDF_AGENT_ROLE`
set). A change reaches the agent at its next start.

## The agent's environments

```
hdf agent up [--role generator|evaluator|planner] [--seed]   # a new environment for you to work in
hdf agent shell                                      # then: hdf-claude
hdf agent status
hdf agent down [--drop-work]                         # ends it
hdf agent run --task TICKET [--role generator|evaluator] [--handoff] [--seed]   # the agent works without a terminal
hdf agent base                                       # builds the base image, if this machine lacks it
hdf agent login                                      # isolation.agent_auth: session, without a token
```

Each `hdf agent up` and each session of `hdf agent run` gets a new
environment: its own clone, containers, network and volumes, under a compose
project of its own (HDF core rule 40). A project has one environment at a
time. It ends when the session ends, with `hdf agent down`, when its container
stops, or at the time limit. A background process of hdf waits for that, and
then:

1. stops the agent;
2. saves the work that is on no remote branch in
   `.hdf/environments/<id>/unpushed/`: `commits.bundle` (branches, tags,
   stashes and what was only staged: `git bundle list-heads`, then `git fetch
   commits.bundle <ref>`), `changes.patch` (`git
   apply`) and `nested.tar.gz` (git repositories inside the clone, and its
   submodules, also when they have no change). Files that git ignores, and
   commits that only the reflog names, are not saved. When it cannot save the work, it deletes
   nothing, says why in `hdf agent status` and tries again later:
   `hdf agent down --drop-work` deletes the work without saving it;
3. deletes the containers, the network, the volumes and the clone, and checks
   that nothing is left. It takes only what the engine labels as this
   environment's;
4. records the end.

What outlives an environment: `.hdf/environments/<id>/` in the developer's
checkout (log, activity, screenshots, unpushed work), which no other
environment mounts; the record; and, with `agent_auth: session`, the Claude
login (`.credentials.json` in the volume `hdf-<project>_claude`). hdf deletes
the rest of that volume at each start and end. Every process in an environment
can read that login and the keys of `agent.env`.

The record is `~/.config/hdf/records/<project>.jsonl`, which no container
mounts: `environment_created` and `environment_destroyed`, with the fields of
the HDF core's telemetry schema, the reason and the exit code. The agent gets
its environment's identifier in `HDF_ENVIRONMENT_ID`.

The state that the end needs is in `~/.config/hdf`, so the developer's checkout
can change branch while an agent works. When hdf itself is cut off (the machine
restarts), the next `hdf agent up`,
`run` or `down` destroys what was left. The container also ends by itself two
minutes after the time limit.

The profiles set the limits. Without them no agent starts, and a project can
only be stricter than its organization:

```yaml
isolation:
  limits:
    memory: 4g          # of the agent's container; the project's services have none
    cpus: 2
    processes: 512
    max_minutes: 120    # from the agent's start to its end
```

`hdf agent up`:

1. runs `hdf project check`;
2. clones the checkout for the new environment;
3. builds the base image when this machine does not have its tag, then the
   project's image (`hdf/agent/Dockerfile`);
4. makes the folders of `x-hdf-agent.volumes` belong to `agente`;
5. runs `x-hdf-agent.prepare` in a container without the firewall (to fetch
   the project's dependencies from hosts the agent cannot reach). That
   container has the project's code, but none of the agent's keys and no
   Claude login. The volumes are new, so it runs in full each time;
6. starts the project's services and the agent, and waits for the firewall.

To work in an editor, attach it to the running agent container.

`hdf agent run` starts the Generator (the default) or the Evaluator on one
task, without a terminal, so the specialist's Claude session can start the
agents. The specialist's session may not redirect output or write files, so
hdf writes the session's log itself:

1. Reads the task's HDF state from the tracker (the tracker's token in the
   shell, as for `hdf task`). The Generator starts on `ready`; on rework it
   starts on `executing` (attempt 2 or more), on `evaluating` after a failed
   evaluation, on `internal_acceptance`, and on `blocked` when the task was
   blocked while `executing`: its prompt says to check that the cause is
   solved and to record the unblock itself (`hdf task move executing`; only
   the Generator writes that note). The Evaluator starts on
   `executing` (it moves the task to `evaluating`) or on `evaluating` without
   a result. In another state hdf stops and says which state the task is in.
2. Creates an environment as `hdf agent up --role` does, and checks
   `HDF_AGENT_ROLE` and `/etc/hdf/role` in the container. It stops when the
   project already has one in use. When a later step fails, it destroys the
   environment.
3. With `isolation.agent_workspace: own_clone`, puts the clone on its base
   branch as `origin` has it, with the agent's credentials. The developer's
   local branches do not stay in it. The base branch is
   `repository.branches.qa` when it names one branch (agent branches
   integrate there, as `feature/*` into `development`); when qa is unset or
   a pattern, the remote's default branch (`origin/HEAD`). A qa list of
   several branches, or a qa branch that origin lacks, stops `run`. hdf says
   which branch it used and where it came from. With `checkout` it leaves the developer's checkout as it is.
4. Runs `hdf task use TICKET` in the container, then starts
   `hdf-claude -p "<the role's prompt>"` as `agente` in `/workspace`, in the
   background, with the permission mode of `isolation.agent_permission_mode`
   (required by `run`; one of `acceptEdits`, `auto`, `bypassPermissions`,
   `default`, `dontAsk`, `manual`, `plan`). The log goes to
   `.hdf/environments/<id>/runs/TICKET-ROLE-TIMESTAMP.log` in the developer's
   checkout (`/workspace/.hdf/runs/` in the container), next to a `.status` file;
   hdf prints its path and returns. The log fills while the agent works:
   one JSON event per line (`--output-format stream-json`); the last line,
   `"type":"result"`, holds the agent's final answer.
5. With `--handoff`, or `workflow.handoff.generator_to_evaluator: automatic`
   in the profile, it waits until the Generator ends and its environment is
   destroyed. When the Generator exits with code 0 and the task lets the
   Evaluator start, hdf starts it the same way, in a new environment. The
   Evaluator sees only what the Generator pushed. Otherwise it says which state the task is in and exits.
   Ctrl-C stops the wait; the Generator goes on. In a Claude session, run a
   handoff in the background: it lasts as long as the Generator.

```yaml
isolation:
  agent_permission_mode: bypassPermissions   # the container is the sandbox
workflow:
  handoff:
    generator_to_evaluator: automatic
```

`hdf agent login` runs `claude auth login` in a one-off agent container,
behind the same firewall, with an empty folder in place of the project. The
login stays in the volume `hdf-<project>_claude`, so renaming the project needs
a new login.

| | |
| --- | --- |
| User | `agente`, no sudo, `no-new-privileges` |
| Outbound | Anthropic, the forge's hosts, the tracker's hosts (from its adapter), the profiles' hosts (`.devcontainer/allowlist.txt`, read-only; see Firewall), the project's services. Nothing else: no `host.docker.internal`, no other project's services |
| Entrypoint | hdf's, mounted read-only: the project's Dockerfile cannot change the firewall |
| Project folder | a clone made for the environment (`own_clone`) or the developer's checkout; `.git/hooks` read-only; the developer's `.env` is not there. `.hdf/` is `.hdf/environments/<id>/` of the developer's checkout, so `hdf watch` and the specialist see activity and screenshots |
| Its app | `http://localhost:<port>` on the developer's machine, when `x-hdf-agent.port` is set |
| Image | `node:22-bookworm-slim` with Claude Code, the forge's tool, Chromium and Playwright MCP, plus the project's Dockerfile. No C compiler: a project that needs one adds it to its Dockerfile |
| Browser | headless Chromium; Playwright MCP through `hdf-claude`. Screenshots in `.hdf/screenshots/` |
| HDF plugins | `hdf` (core rules), `hdf-tools` (task guard, session brief) and the organization packs' plugins, read-only at `/opt/hdf/plugins`, loaded by `hdf-claude`. Plain `claude` in the container does not load them |
| Tracker | only through `hdf task` and the adapter mounted read-only at `/opt/hdf/adapters` (internal notes); the agent gets no tracker MCP, which could post public comments |

## Tasks

```
hdf task list
hdf task use ABC-15                 # choose the task; warns when it has no HP
hdf task move ready --fn specialist --hp 5 --drive D3,R2,I2,V4,E3
hdf task move --fn specialist --hp 2 --drive D1,R2,I1,V1,E1 --internal ABC-15 ready
                                    # an internal task: no client, delivery goes to closure
hdf task move executing             # in the container, --fn comes from HDF_AGENT_ROLE
                                    # outside it, only --fn specialist: the agents run in the container
hdf task move --fn specialist --prev ABC-15 ABC-31 planning   # new task after a client rejection
hdf task show ABC-15                # state, HP, time in each state (America/Bogota),
                                    # the latest evaluation and its findings
hdf task notes ABC-15               # every HDF note: DRIVE, reasons, evidence, findings
hdf task remark --note "Production data done." ABC-15   # a note that keeps the state, also after closure
hdf task release --event deployment --content 3f2a9c1 --evidence https://ci.example.test/d/7 ABC-15   # specialist: a release note
hdf task move --fn specialist --reason reassigned ABC-15 ready   # executing -> ready: reassign it
hdf task guard                      # exit 2 when no task is chosen (PreToolUse hook)
```

`move` validates the transition (`notes` package) and the status change the
tracker allows, writes the note (the adapter refuses when it cannot keep it
internal), then moves the tracker status. A refused move writes nothing. A client rejection closes the task;
the new task names the old one with `--prev` on its first note (HDF rule 24).
`show` also lists the release events (approval, integration, deployment,
rollback, correction) that the specialist records by hand
(`plugins/hdf-tools/telemetry/EVENTS.md`).
In the agent container `move` writes only as the container's role, which the
entrypoint records in `/etc/hdf/role` (root-owned): emptying `HDF_AGENT_ROLE`
does not let a generator write the evaluator's notes. Needs the tracker's
token in the environment.

`--needs-qa` goes only on the specialist's move to `ready`: the criteria are
checked in QA. With `hdf agent run --handoff`, after the Generator ends, hdf
waits until the Generator's pull request is merged into
`repository.branches.qa` (a person merges it), then 5 minutes for the deploy,
then until `environments.qa.url` answers; then it starts the Evaluator.
Ctrl-C stops the wait and prints the command to start the Evaluator later. A
deploy has no standard end signal, so the Evaluator also checks that QA shows
the revision; when it does not, it moves the task to `blocked`
(`qa_not_deployed`) instead of ending without a verdict, and its next run
unblocks it.

Before an Evaluator session, `hdf agent run` asks `environments.qa.url` from
the agent container (its firewall, `QA_BASIC_AUTH` from `agent.env` on
stdin). When QA does not answer, asks for basic auth, refuses the password
or answers 5xx, the Evaluator does not start and hdf says what to fix.
`--skip-qa-check` starts it anyway; it then moves the task to `blocked`
(`qa_no_access`) for the criteria it cannot check, and a person checks them.

`--internal` goes on the specialist's move to `ready`: the task has no
client. It goes from `delivery` to `closure`; `verdict` is refused, and a
client task cannot skip `verdict`. When the plan missed it, the specialist
marks it on `delivery -> closure` with `--reason` and `--note`.

`release` records a release event (`approval`, `approval_invalidated`,
`integration`, `deployment`, `rollback`, `correction`) as the specialist,
from a person's token; the agent container refuses it. With
`workflow.delivery_needs_deployment: true` in the profile, the move to
`delivery` needs a `deployment` note of the current attempt, or `--reason
no_release` when there is nothing to deploy; the refusal lists the `Release
steps` section of the task description.

## Maintainer role

A person who fixes HDF infrastructure (criteria, tests, `hdf/`, CI,
`.devcontainer/`, `CODEOWNERS`, root `*.md`) from the specialist's session
uses the recorded exception to rule 19, in their own terminal, never from a
Claude session (the guard denies `hdf role use` there):

```
hdf role use maintainer --reason "fix the CI workflow" [--for 2h]
hdf role show                       # the active role and the time left
hdf role clear                      # back to the host role
```

- The organization allows it with `isolation.maintainer.allowed: true` and
  caps it with `isolation.maintainer.max_hours`; `--for` defaults to that cap.
- `use` writes `~/.config/hdf/roles/<meta.name>.json` (mode 0600, this
  checkout's path): outside the project and outside every folder the agent
  container mounts. The core guard reads it on every call and, until it
  expires, lets the session write HDF paths, commit, push to work branches
  and open pull requests; never application code. The integration still needs
  another specialist's approval (rule 8).
- Each `use` and `clear` adds a line to `~/.config/hdf/roles/<meta.name>.log`
  (mode 0600: event, time, expiry, person, reason), out of the agent's reach,
  and an internal note on the chosen task: the record of authority.
- `hdf watch` shows the role and its time left. It never runs in the agent
  container.

## Trackers

The profile names the tracker's adapter, and the adapter does the rest:

```yaml
workflow:
  tracker_adapter: plane          # runs hdf-tracker-plane
  tracker_host: api.plane.so      # the adapter's host (self-hosted Plane: its own host)
  tracker_project_id: 9b1c…       # in the project's profile
  tracker_options:                # the adapter's own settings
    workspace: acme
    bots: agent@example.com       # Plane: the agents' accounts
telemetry:
  sink: plane-internal-notes      # <tracker_adapter>-internal-notes
```

An adapter is a program named `hdf-tracker-<name>` that speaks
`hdf-tracker/v1`: for each call `hdf` writes one JSON request to its stdin
(`describe`, `whoami`, `tasks`, `find`, `notes`, `add_note`, `set_status`)
and reads one JSON answer (`tracker/tracker.go`). A task may carry a
`description` (plain text): `hdf task show` prints it, and the prompts of
`hdf agent run` tell the agents to read it there as data, never as rules. `hdf` gives it only `PATH`,
`HOME`, the proxy and certificate variables, and the one token variable it
names in `describe`. In Go, `tracker.Serve` does the protocol; an adapter
implements `tracker.Tracker` and passes `trackertest.Contract`.

| Adapter | Where | Token |
| --- | --- | --- |
| `plane` | `cmd/hdf-tracker-plane` (Plane API v2; tested against a fake that follows its documentation, not against Plane itself) | `HDF_PLANE_TOKEN` |

Organization packs bring other adapters (see Organization packs).

`make install` builds this folder's adapters (`scripts/build-adapters.sh`:
`cmd/hdf-tracker-*`) for this machine
and for Linux arm64 and amd64, into `~/.config/hdf/adapters/<os>-<arch>/`
(`HDF_ADAPTERS_DIR` overrides it).

## Live view

```
hdf watch                           # open tasks, their HDF steps and what the agent does
hdf watch --demo                    # a made-up project that moves on its own
hdf watch --no-anim --every 60s     # no motion (also HDF_NO_ANIM=1); read the tracker each minute
hdf watch --wall --title "Client"   # one project for an office screen (one tmux pane each)
```

One screen, updated live. On top of every view, two lines:

- **Points**: the HP of the plans in progress (plans with an open task) as
  one bar: done (closed tasks), in flow (executing and after) and to do
  (planning, ready), with the share done and the open tasks without HP.
- **Who's on**: the specialist with the tasks that wait for them (blocked
  ones too), and each agent function with its tasks and running call.

Three views (`tab`, `1`, `2`, `3`):

- **Tasks**: a table of the open tasks with named columns (task, flow,
  step, time in step, HP, who has it), grouped by who they wait for:
  agents at work, waiting for a person, in planning. Beside it (or under it
  on narrow screens), the selected task: where it is on the HDF line, what
  happens now, the next step and who does it, time in each step, and the
  agent's work on that task (calls per minute, running call, where its time
  went, last calls).
- **Board**: one column per HDF step, joined as stations on a line, each
  with its task count and HP. A card shows the ticket, HP, title and what
  happens now (running call, block reason, or who holds it and for how long).
  Empty steps stay narrow. Left/right jumps to the nearest step with a task.
  Below 14 columns per step the board becomes a list grouped by step.
- **Agents**: the orchestration. The specialist on top and the agent
  functions under it in flow order (planner, generator, evaluator), one row
  each: status (working, holding, idle), tasks, running call, calls, errors,
  last call and calls per minute; running subagents hang under their
  function, and the last row counts the work sent back. Under it: a timeline
  per agent and subagent over 30 minutes, where the agents' time went, and
  the last calls of every agent with their task. A task's work counts for
  the function its activity names.

The layout follows the terminal size. Below 60 columns or 16 rows (a small
tmux pane) each task takes one line, plus one line on the agent. From 120
columns the task and the agent sit side by side. When rows run short, the
least important blocks go first: last calls, timeline, time in each step.

### Office screen

`--wall` draws one project for a shared screen that tmux splits into panes,
one `hdf watch --wall` per project. It is read from a distance and takes no
keys but `q`:

- A full-width band with the project and its status: green "all flowing",
  yellow "to check", red alerts (it pulses while something is blocked).
- The share of HP done in large figures, the HP bar and the counts.
- The flow as stations with their task counts, and who is on.
- Alerts, worst first: a blocked task, WIP over the limit, an agent that
  stopped in executing, the client silent for 2 days in delivery or
  verdict, a ready task not started for a day, a task without HP.
- As room allows: the tasks in execution and the ones that wait for the
  specialist, each with its next step.

The pane title carries the status too (`✖ Client · 1 alert`), so tmux shows
it on the pane border. Live agent activity shows only when the agents run
on the same machine; states, points and alerts come from the tracker.

```
tmux new-session -d -s wall "hdf watch --wall --dir ~/clients/acme"
tmux set -t wall pane-border-status top
tmux set -t wall pane-border-format " #{pane_title} "
tmux split-window -t wall "hdf watch --wall --dir ~/clients/globex"
tmux select-layout -t wall tiled
tmux attach -t wall
```

With `--demo`, each `--title` gets a different made-up project, to try a
wall without a tracker.

Steps come from a `watch.Source`: the tracker's notes, through its adapter. Activity comes from the plugin's hook
(`plugins/hdf-tools/telemetry/ACTIVITY.md`). Colors follow `NO_COLOR` (then
categories show as letters), and every state also has its own symbol. Keys:
up/down task, left/right step (Board), `tab` view, `r` reload, `a` animation,
`q` quit.

## Tests

```
make test   # format, vet, unit tests (fake trackers)
make e2e    # whole flow on a copy of testdata/e2e-project against the local
            # container engine; removes what it creates
```

## Limits

- Outbound traffic is allowed by address. A local DNS (dnsmasq) resolves only
  the allowed hosts and adds each address it gets to the firewall set, so a
  host that changes address stays reachable. Other names do not resolve, and
  the agent cannot use any other DNS server. Allowing a host also allows its
  subdomains.
- Tested on macOS (Docker Desktop, arm64) with `HDF_ENGINE: docker`. On Linux, files the agent writes in
  the shared folder belong to the container user.
