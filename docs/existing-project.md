# Existing project on a new machine

The project already has `hdf/` and `.devcontainer/` in git. You start work on
another computer. Do [New machine](new-machine.md) first.

## 1. Clone and switch to a work branch

```
git clone git@github.com:<owner>/<repo>.git <project folder>
cd <project folder>
git switch -c feature/hdf-<you>
```

Put the project's `.env` in the folder as usual (from the team's secret
store), so your local stack runs.

## 2. The agent's environment on this machine

```
hdf project init --move-env
```

`init` reads the name and the Claude access from `hdf/profile.yml`, so it
asks nothing about them. It creates this machine's part: the agent's keys
file, its port and `.devcontainer/.env`. The files in git stay
as they are.

When it asks for keys: the agent's keys live on each machine
(`~/.config/hdf/projects/<project>/agent.env`) and never in git. Get them as
in [Keys](keys.md). A GitHub or tracker token from another machine works
too, if its owner agrees; a Claude login does not move (sign in again with
`hdf agent login` or a new `claude setup-token`).

## 3. Check and start

```
hdf doctor            # the machine and this project
hdf agent up
hdf project seed      # test data, when the project has hdf/agent/seed
```

When you trust the folder in Claude Code, it adds the organization's
marketplace that `.claude/settings.json` declares. Install the plugin once on
this machine if `hdf doctor` says it is missing (step 5 of
[New machine](new-machine.md)).

If `init` reports `replaced .devcontainer/...`, the files in git are older
than your `hdf` or than `hdf/agent/`. Review the diff and commit it on the
work branch.
