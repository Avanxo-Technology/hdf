# New machine

Do these steps once per computer. They take about 20 minutes, most of it the
first Docker build.

## 1. Install the tools

| Tool | Version | Check |
| --- | --- | --- |
| Go | the version in `cli/go.mod` (1.26 or later) | `go version` |
| A container engine: Docker Desktop, OrbStack, Colima or Docker Engine | running | `docker info` |
| git and the GitHub CLI | any recent | `gh --version` |
| python3 | any 3.x | `python3 --version` |
| Claude Code | recent | `claude --version` |

## 2. Get the repository

```
git clone https://github.com/Avanxo-Technology/hdf.git ~/src/hdf
```

Your organization's pack may be private: then you need read access to it and
git credentials for GitHub (`gh auth login` and `gh auth setup-git`) before
step 4.

## 3. Install the hdf command

```
cd ~/src/hdf/cli
make install
```

`make install` puts into `~/.config/hdf`:

- `bin/`: `hdf` for this machine, and the Linux builds the agent container uses;
- `plugins/`: the HDF core (at the commit the marketplace pins) and `hdf-tools`;
- `adapters/`: the tracker adapters that come with the CLI (Plane) for this
  machine and Linux;
- `source`: the folder of this CLI, which organization packs build against.

Add `hdf` to your `PATH` in your shell file (`~/.zshrc`):

```
export PATH="$HOME/.config/hdf/bin:$PATH"
```

Open a new terminal and check: `hdf version`.

## 4. Add your organization's pack

Your organization gives you the address of its pack: its profile, its Claude
Code plugin and its tracker adapter. You need read access to it.

```
hdf org add <owner>/<repo>          # a GitHub repository, or any git URL
hdf org list
```

The pack's own README says what else it needs (for example, which plugin to
install in step 6).

## 5. Your own tracker token (specialist)

`hdf task` on your machine writes as you, the specialist. It needs your own
tracker token, in the variable the tracker's adapter names (`hdf doctor --dir
<project>` shows it, e.g. `HDF_PLANE_TOKEN`). This is not the agent's bot
token: the CLI refuses specialist steps from a bot token.

Do not write the token into a file. On macOS, keep it in the Keychain:

```
security add-generic-password -a "$USER" -s hdf-tracker -w      # asks for the token
```

and read it in `~/.zshrc` (with your tracker's variable):

```
export HDF_PLANE_TOKEN="$(security find-generic-password -a "$USER" -s hdf-tracker -w 2>/dev/null)"
```

## 6. Install the plugins in Claude Code

In Claude Code, from your organization's marketplace (the pack's README names
it and the plugin):

```
/plugin marketplace add <owner>/<repo>
/plugin install <organization plugin>@<marketplace>
```

The HDF core and `hdf-tools` install with it as dependencies. Start Claude Code
from a terminal that has the `PATH` and the token from steps 3 and 5.

## 7. Check

```
hdf doctor                            # tools, installed files, the pack, plugins; FIX lines say what to do
hdf infra up && hdf infra status      # shared Mongo and Redis for the agents
```

Run `hdf doctor --dir <project>` in a project to check it too.

## Keep it up to date

After `git pull` in `hdf`, run `make install` again: it installs your
organization's pack again too. `hdf org update` brings the pack's new commits.
Then run `hdf project init` in each project: it updates the tracker hosts and the
adapters the agent container uses (`hdf project check` says when it is needed).
