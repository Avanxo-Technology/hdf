# New machine

Do these steps once per computer. They take about 20 minutes, most of it the
first build of the agent's image.

## 1. Install the tools

| Tool | Version | Check |
| --- | --- | --- |
| A container engine that hdf supports. Keep the one you have: today, any that gives the `docker` command and `docker compose` (Docker Desktop, OrbStack, Colima, Docker Engine). See [Container engine](../cli/README.md#container-engine) | running | `hdf engine`, after step 2 |
| git and the GitHub CLI | any recent | `gh --version` |
| curl and tar | any | `curl --version` |
| Claude Code | recent | `claude --version` |

Go is not needed. Your organization's pack may be private: then you need read
access to it and git credentials for its forge (on GitHub: `gh auth login`
and `gh auth setup-git`) before step 3.

## 2. Install the hdf command

```
curl -fsSL https://raw.githubusercontent.com/Avanxo-Technology/hdf/main/install.sh | sh
```

It downloads the latest release for your system (macOS or Linux, arm64 or
amd64), checks it against the release's checksums, and puts into
`~/.config/hdf`:

- `bin/`: `hdf` for this machine, and the Linux builds the agent container uses;
- `plugins/`: the HDF core (at the commit the release pins) and `hdf-tools`;
- `adapters/`: the tracker adapters that come with hdf (Plane) for this
  machine and Linux.

`HDF_VERSION=v0.1.0` before `sh` installs that release instead of the latest.

Add `hdf` to your `PATH` in your shell file (`~/.zshrc`):

```
export PATH="$HOME/.config/hdf/bin:$PATH"
```

Open a new terminal and check: `hdf version`.

### From the source (people who change hdf or write adapters)

With Go (the version in `cli/go.mod`):

```
git clone https://github.com/Avanxo-Technology/hdf.git ~/src/hdf
cd ~/src/hdf/cli
make install
```

`make install` builds the same files, and records the source folder in
`~/.config/hdf/source`: organization packs whose built adapters are missing or
behind build against it.

## 3. Add your organization's pack

Your organization gives you the address of its pack: its profile, its Claude
Code plugin and its tracker adapter. You need read access to it.

```
hdf org add <owner>/<repo>          # a GitHub repository, or any git URL
hdf org list
```

The pack's own README says what else it needs (for example, which plugin to
install in step 5).

## 4. Your own tracker token (specialist)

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

Other places that keep the token out of files work the same way: the shell
file reads the token when the terminal starts.

| Where | Store it once | Line in the shell file |
| --- | --- | --- |
| macOS Keychain | `security add-generic-password -a "$USER" -s hdf-tracker -w` | `export HDF_PLANE_TOKEN="$(security find-generic-password -a "$USER" -s hdf-tracker -w 2>/dev/null)"` |
| 1Password CLI | an item `hdf-tracker` in your vault | `export HDF_PLANE_TOKEN="$(op read op://Private/hdf-tracker/credential 2>/dev/null)"` |
| Linux (GNOME Keyring, KWallet) | `secret-tool store --label=hdf-tracker service hdf-tracker` | `export HDF_PLANE_TOKEN="$(secret-tool lookup service hdf-tracker 2>/dev/null)"` |
| pass | `pass insert hdf/tracker` | `export HDF_PLANE_TOKEN="$(pass show hdf/tracker 2>/dev/null)"` |

Never write the token itself in the shell file: other programs and backups
read it.

## 5. Install the plugins in Claude Code

Add your organization's marketplace (the pack's README names it and the
plugin):

```
claude plugin marketplace add <owner>/<repo>
```

HDF runs only in the projects that use it: never enable its plugins for every
project (user scope). The HDF guard blocks merges and pushes, and at user scope
it does so in all your projects. A project set up with HDF enables the plugins
in its `.claude/settings.json`; Claude Code offers to install them when you
open it. To set up a new project, from its folder:

```
claude plugin install <organization plugin>@<marketplace> --scope project
```

It enables the organization's plugin and its dependencies, the HDF core and
`hdf-tools`, in that project only. Start Claude Code from a terminal that has
the `PATH` and the token from steps 2 and 4.

## 6. Check

```
hdf doctor                            # tools, installed files, the pack, plugins; FIX lines say what to do
```

Run `hdf doctor --dir <project>` in a project to check it too.

## Keep it up to date

Run the `curl … | sh` line of step 2 again for a new release (or `git pull`
and `make install` from the source): it installs your organization's pack
again too. `hdf org update` brings the pack's new commits.
Then run `hdf project init` in each project: it updates the tracker hosts and the
adapters the agent container uses (`hdf project check` says when it is needed).
