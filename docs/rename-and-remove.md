# Rename and remove

## Rename a project

Change `meta.name` in `hdf/profile.yml`, then:

```
hdf project init --rename
```

A new name is a new agent stack: new database users, ports and Claude login.
`--rename` copies the agent's keys. Sign the agent in to Claude again if it
used `hdf agent login`. The old stack stays until you remove it:

```
hdf project remove --name <old-name>
```

## Remove a project from this machine

```
hdf agent down
hdf project remove --restore-env            # keeps the database
hdf project remove --restore-env --drop-data # also deletes the agent's database
```

- `--restore-env` puts the project's `.env` back in the folder.
- `remove` deletes the agent's own clone. It stops when the clone has
  uncommitted changes or commits that are on no remote branch. Push them, or
  add `--drop-work` to discard them.

## Remove an organization's pack from this machine

```
hdf org list
hdf org remove <name>
```

It takes the pack's plugins, adapters and clone off `~/.config/hdf`. Projects
that use its profile stop working with `hdf task` until the pack is added
again. Uninstall its plugin in Claude Code too (`claude plugin list`).

## Remove HDF from a machine

1. Save what you need: push the agents' work, and keep the bot tokens of
   `~/.config/hdf/projects/*/agent.env` in the team's secret store if you will
   use them again.
2. In each project: `hdf agent down` and
   `hdf project remove --restore-env --drop-data`.
3. Shared infrastructure: `hdf infra down`, then remove the Docker network
   `hdf-agents` and the images `hdf-agent-gosite:*`.
4. Delete `~/.config/hdf` (with the organization packs) and the `PATH` and
   token lines in `~/.zshrc`.
5. Remove the plugins: `claude plugin list` shows them. Uninstall each one of
   the organization's marketplace (`claude plugin uninstall <plugin>@<marketplace>`,
   `hdf` and `hdf-tools` too), then `claude plugin marketplace remove <marketplace>`.
