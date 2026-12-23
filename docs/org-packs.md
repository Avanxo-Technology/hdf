# Organization packs

A pack is a git repository that holds what one organization adds to HDF: its
profile, its Claude Code plugin and its tracker adapters. People in the
organization install it with:

```
hdf org add <owner>/<repo>          # GitHub over HTTPS; or any git URL, or a local folder
```

A private pack installs only for people with read access to it.

## Use a pack

| Command | What it does |
| --- | --- |
| `hdf org add SOURCE` | clone the pack into `~/.config/hdf/orgs/<name>`, copy its plugins, install its adapters |
| `hdf org update [NAME]` | `git pull --ff-only` in the clone, then install it again (every pack without NAME); when the new commit does not install, the previous one stays |
| `hdf org list` | the packs, their commit, plugins and adapters |
| `hdf org remove NAME` | take its plugins, adapters and clone off this machine |
| `hdf org sync` | install every pack again from its clone, without fetching its commits (`install.sh` and `make install` run it) |
| `hdf org dist [--dir .] [--source CLI] OUT` | build the pack's adapters for its `hdf-dist` branch (the pack's CI runs it) |

`hdf org add` needs hdf installed first (`install.sh` or `make install`): the
HDF core and `hdf-tools` must be in `~/.config/hdf/plugins`. It installs each
adapter from the pack's `hdf-dist` branch when that branch was built from the
adapter's code in the pack's last commit. Else it builds the adapter with Go,
which needs `make install` from the source; without it, it says why and
stops. When it fails, it leaves nothing behind, so you can run it again.

After `hdf org add`, add the pack's marketplace in Claude Code and enable the
organization's plugin per project (`--scope project`), as the pack's README
says: never at user scope, where the HDF guard runs in every project. A pack's
bootstrap skill declares the plugin and its dependencies, the HDF core and
`hdf-tools`, in the project's `.claude/settings.json`: Claude Code does not
enable dependencies on its own.

## Make a pack

```
my-pack/
├── hdf-org.yml
├── .claude-plugin/
│   └── marketplace.json
├── plugins/
│   └── acme-hdf/
│       ├── .claude-plugin/plugin.json
│       ├── profile/org-profile.yml
│       └── skills/...
└── adapters/
    └── jira/                  # builds hdf-tracker-jira
        ├── go.mod
        └── main.go
```

### `hdf-org.yml`

```yaml
name: acme                     # lowercase letters, digits and dashes
description: Acme's HDF profile and Jira adapter
marketplace: .claude-plugin/marketplace.json   # the default
adapters:
  - adapters/jira
```

Paths must stay inside the pack.

### The marketplace

The pack's marketplace lists the HDF core and `hdf-tools`, both pinned by
commit, and the organization's plugin. Claude Code installs the organization's
plugin and its dependencies from it.

```json
{
  "name": "acme",
  "owner": { "name": "Acme" },
  "plugins": [
    {
      "name": "hdf",
      "source": { "source": "github", "repo": "Guarapo/hdf-claude", "sha": "<commit>" }
    },
    {
      "name": "hdf-tools",
      "source": {
        "source": "git-subdir",
        "url": "Avanxo-Technology/hdf",
        "path": "plugins/hdf-tools",
        "sha": "<commit>"
      }
    },
    { "name": "acme-hdf", "source": "./plugins/acme-hdf" }
  ]
}
```

Use the commits that `.claude-plugin/marketplace.json` of this repository pins
(for `hdf`) and a commit of this repository (for `hdf-tools`).

`hdf org add` copies only the plugins with a relative source (`./...`) to
`~/.config/hdf/plugins`. For the agent containers, the HDF core and
`hdf-tools` that `make install` staged are used, not the pack's pins: keep
them on the same commits.

### The agents' hosts

Your organization decides which hosts its agents may reach, in
`isolation.network_allowlist` of the profile: a host opens it for every
agent, and a pattern says which hosts a project may add with
`hdf firewall add`. Without the key, projects add any host. See
[The agent's firewall](firewall.md).

### The plugin

`plugins/acme-hdf/.claude-plugin/plugin.json` depends on the core and on
`hdf-tools`:

```json
{
  "name": "acme-hdf",
  "version": "0.1.0",
  "description": "Acme's organization profile for HDF.",
  "dependencies": ["hdf", "hdf-tools"]
}
```

`profile/org-profile.yml` is the organization profile. Start from the
adoption profile of the HDF core, and set at least:

```yaml
workflow:
  tracker_adapter: jira          # hdf-tracker-jira
  tracker_host: acme.atlassian.net
  timezone: America/Bogota
  states:                        # tracker status of each HDF state
    backlog: To Do
    planning: To Do
    ready: Selected
    executing: In Progress
    evaluating: In Progress
    awaiting_review: In Review
    internal_acceptance: In Review
    delivery: Done
    verdict: Done
    closure: Done
    blocked: Blocked
    cancelled: Cancelled
telemetry:
  sink: jira-internal-notes      # <adapter>-internal-notes
  marker: hdf:v1
```

A skill that copies the profile into a project (`hdf/org-profile.yml`) and
declares the marketplace in the project's `.claude/settings.json` saves each
team the manual steps.

### An adapter

Each folder in `adapters` is a Go module. Its name gives the program name
(`hdf-tracker-<folder>`). It requires this repository's CLI module with no
`replace`: `hdf org dist` and `hdf org add` build it with a `go.work` that
uses the CLI source (`--source`, or the one `make install` recorded).

```
module example.com/acme-pack/adapters/jira

go 1.26.0

require github.com/Avanxo-Technology/hdf/cli v0.0.0
```

```go
package main

import (
	"context"
	"os"

	"github.com/Avanxo-Technology/hdf/cli/tracker"
)

func main() {
	os.Exit(tracker.Serve(context.Background(), os.Stdin, os.Stdout, newJira))
}

// newJira reads the profile's configuration and the token, and returns a
// tracker.Tracker.
func newJira(cfg tracker.Config) (tracker.Tracker, error) { ... }
```

Rules for an adapter:

- `Describe` names the token variable (`HDF_JIRA_TOKEN`), where the token comes
  from, the tracker's hosts and the status changes it allows. The token must
  be the whole value of `Authorization` (after `Bearer` or in Basic),
  `X-Api-Key` or `Private-Token`, over https on port 443: in the agent's
  container it is a placeholder that `hdf-keys` replaces only there.
- `Whoami` says whether the token is a person's or a bot's: `hdf` refuses
  specialist steps from a bot.
- `AddNote` writes only internal notes, and fails when the tracker cannot keep
  a note internal.
- Test it with `trackertest.Contract` against a fake of the tracker's API.

To test a pack's adapters while you write them, put a `go.work` in the pack
that uses both the adapter and `cli/` of a clone of this repository, and do
not commit it.

An adapter name that this repository or another pack already brings is
refused.

### Publish built adapters

Machines that installed hdf with `install.sh` have no Go. They install the
pack's adapters from its `hdf-dist` branch: for each adapter, `source` (the
git tree of its folder) and one binary per system (`darwin-arm64`,
`darwin-amd64`, `linux-arm64`, `linux-amd64`). `hdf org dist` builds that
layout; the pack's CI publishes it after each push to `main`:

```yaml
  dist:
    if: github.ref == 'refs/heads/main'
    runs-on: ubuntu-latest
    permissions:
      contents: write
    steps:
      - uses: actions/checkout@<sha>            # the pack; keeps its token to push hdf-dist
      - uses: actions/checkout@<sha>
        with:
          repository: Avanxo-Technology/hdf
          path: hdf
          persist-credentials: false
      - uses: actions/setup-go@<sha>
        with:
          go-version-file: hdf/cli/go.mod
      - name: Build the adapters
        run: |
          (cd hdf/cli && GOWORK=off go build -o "$RUNNER_TEMP/hdf" .)
          "$RUNNER_TEMP/hdf" org dist --source hdf/cli "$RUNNER_TEMP/dist"
      - name: Publish the hdf-dist branch
        run: |
          export GIT_INDEX_FILE="$RUNNER_TEMP/dist.index"
          git --work-tree="$RUNNER_TEMP/dist" add -A
          tree=$(git write-tree)
          commit=$(git -c user.name="hdf dist" -c user.email="hdf-dist@invalid" commit-tree "$tree" -m "adapters of $GITHUB_SHA")
          git push --force origin "$commit:refs/heads/hdf-dist"
```

Until the branch matches the last commit, machines without Go cannot install
the changed adapter; `hdf org update` keeps the previous one. Anyone who can
push to the pack can change these binaries: give push access only to the
people who may change its code.

### Check it

```
hdf org add ./my-pack        # a local folder works too (it must be a git repository)
hdf org list
hdf doctor --dir <a project with the pack's profile>
```
