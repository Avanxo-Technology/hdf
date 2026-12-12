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
| `hdf org add SOURCE` | clone the pack into `~/.config/hdf/orgs/<name>`, copy its plugins, build its adapters |
| `hdf org update [NAME]` | `git pull --ff-only` in the clone, then install it again (every pack without NAME) |
| `hdf org list` | the packs, their commit, plugins and adapters |
| `hdf org remove NAME` | take its plugins, adapters and clone off this machine |
| `hdf org sync` | install every pack again from its clone, without fetching (`make install` runs it) |

`hdf org add` needs `make install` first: the HDF core and `hdf-tools` must be
in `~/.config/hdf/plugins`, and the adapters build against the CLI's source.
When it fails, it leaves nothing behind, so you can run it again.

After `hdf org add`, install the organization's plugin in Claude Code from the
pack's marketplace, as the pack's README says.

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
`replace`: `hdf org add` builds it with a `go.work` that uses the CLI source
`make install` recorded.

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
  from, the tracker's hosts and the status changes it allows.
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

### Check it

```
hdf org add ./my-pack        # a local folder works too (it must be a git repository)
hdf org list
hdf doctor --dir <a project with the pack's profile>
```
