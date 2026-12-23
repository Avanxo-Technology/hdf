# Troubleshooting

Start with `hdf doctor --dir <project>`: it checks the machine and the
project, and each `FIX` line says what to do. `hdf project check` checks only
the agent of the project.

| Message | Cause | Fix |
| --- | --- | --- |
| `no adapter for the tracker "<name>"` | the organization's pack is not added, or the adapters are older than the profile | `hdf org add <pack>` or `hdf org update`; for Plane, `make install` in `hdf/cli` |
| `plugin hdf-tools: its source is remote and it is not staged` | `hdf org add` ran before `make install` | `make install` in `hdf/cli`, then `hdf org add` again |
| `clone ... (you need read access to it)` | no access to the pack's repository, or git has no credentials | ask your organization for access; `gh auth login` and `gh auth setup-git` |
| `set isolation.limits (...)` | no profile sets the limits of an agent environment | set them in `hdf/profile.yml`, or in the organization's profile |
| `an agent environment is in use: <id>` | the project has one environment at a time | wait for its end, `hdf agent shell` to use it, or `hdf agent down` |
| `cannot save the agent's unpushed work of ...` | the clone or the agent's image is damaged or missing, so hdf deletes nothing | read the message; `hdf agent down --drop-work` deletes the environment and that work |
| `... has name: it would be shared between environments` | a volume or network of `hdf/agent/compose.yml` has a fixed `name` or is `external` | leave them out: each environment has its own |
| `the agent stack hdf-<project> of an earlier hdf still runs` | the machine has a new hdf | `hdf agent down` (its volumes stay) |
| the agent's database is empty | each environment has new volumes | `hdf project seed`, or `--seed` with `hdf agent up` and `run` |
| `the agent's firewall has the tracker hosts ...` | the profile changed the tracker after `init` | `hdf project init` |
| `.devcontainer/... differ from what hdf generates` | `.devcontainer/` in git is older than `hdf` or than `hdf/agent/` | `hdf project init`, then commit the diff |
| `hdf/agent/Dockerfile is missing` or another `hdf/agent/` message | the project has not written its agent files, or hdf does not accept them | fix `hdf/agent/` ([Agent files](agent-files.md)) |
| `GH_TOKEN, HDF_PLANE_TOKEN missing` (your forge's and tracker's tokens) | the agent has no keys on this machine | `hdf project keys` ([Keys](keys.md)) |
| `CLAUDE_CODE_OAUTH_TOKEN missing` | `session` without a token. hdf no longer uses the login of `hdf agent login` | `claude setup-token`, then `hdf project keys`. Delete the old login: `docker volume rm hdf-<project>_claude` |
| `agent.env has NAME, but no host for it` | the agent gets no key without a host | add it to `isolation.keys` ([Keys](keys.md)), or remove it from `agent.env` |
| `hdf keys: ...` with status 403, in the agent's container | the request has another account's key, or goes to a host that takes none | use the variable the agent has, such as `GH_TOKEN` ([Keys](keys.md#how-the-agent-uses-its-keys)) |
| `remove ANTHROPIC_API_KEY` | `session` with a Console key set | `hdf project keys` offers to remove it |
| `repository.branches.work ... REQUIRED` | the project has not named the agent's branches | set them in `hdf/profile.yml` |
| `only a person writes as specialist` | `hdf task move --fn specialist` with a bot token | export your own token ([New machine](new-machine.md), step 4) |
| `no Plane token: set HDF_PLANE_TOKEN` (or your tracker's) | the shell has no token | start the terminal again after step 4 of [New machine](new-machine.md) |
| `the hdf command is not in PATH` (Claude says it at session start) | the plugin runs, but `hdf` is not installed or not in `PATH` | [New machine](new-machine.md), step 2, then start Claude Code again |
| `HDF plugins off for projects without HDF` (FIX) | the HDF plugins are enabled at user scope, so the HDF guard blocks merges and pushes in every project | `claude plugin disable <plugin> --scope user` for each one the line names; HDF projects enable them in `.claude/settings.json` |
| `not enabled here: hdf, hdf-tools` | the project does not enable the HDF plugins | from the project folder: `claude plugin install <organization plugin>@<marketplace> --scope project`, or the organization's bootstrap skill; commit `.claude/settings.json` |
| `hdf: command not found` in a Claude session | Claude Code started without the `PATH` | start Claude Code from a terminal with `~/.config/hdf/bin` in `PATH` |
| `HDF_ENGINE: container engine "…": hdf supports docker` | the shell names an engine hdf has no entry for | unset `HDF_ENGINE`, or add the engine ([CLI reference](../cli/README.md#container-engine)) |
| `no container engine in PATH` | no engine hdf supports is installed, or the terminal lacks its `PATH` | install one the message names, or start the terminal again |
| `several container engines in PATH` | hdf found more than one and could not ask | `hdf engine use <name>` |
| `this machine uses … but … is not in PATH` | the engine you chose was removed or is not in this terminal's `PATH` | install it again, or `hdf engine use <name>` |
| `repository.forge is gitlab: hdf supports github` | hdf has no entry for that forge yet | add the forge to `cli/internal/pack/forge.go` ([CLI reference](../cli/README.md#forges)); the HDF core's guard already covers GitLab |
| `the agent's firewall has the forge hosts …` | the profile changed `repository.forge` | `hdf project init` |
| `the organization's profile does not let projects reach …` | `hdf firewall add` with a host outside the organization's `isolation.network_allowlist` | ask your organization to add the host or a pattern for it ([The agent's firewall](firewall.md)) |
| `.devcontainer/allowlist.txt differ …` | `hdf/profile.yml` was edited by hand | `hdf project init`, then commit |
| a page in the agent's browser lacks fonts or scripts | their hosts are not on the agent's list | `hdf firewall list`, then `hdf firewall add <url>` |
| `.env ... --move-env` | the project's secrets are in the folder the agent would see | `hdf project init --move-env` |

If something else fails, run the command again with its output and open an
issue in this repository with it. Do not paste keys or tokens.
