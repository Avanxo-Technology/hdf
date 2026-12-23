# The agent's firewall

The agent's container reaches only the hosts on its list. The list has two
parts: the hosts every agent needs, which hdf adds, and the hosts your
organization and your project choose.

| Hosts | Who decides | Where |
| --- | --- | --- |
| Claude Code (Anthropic) | hdf | hdf's base image |
| the forge (GitHub) | hdf, from `repository.forge` | hdf |
| the tracker | the tracker's adapter | the organization's pack |
| the project's services | the project | `hdf/agent/compose.yml` |
| hosts for every project of the organization | the organization | its profile, `hdf/org-profile.yml` |
| hosts for one project | the project, within what the organization allows | `hdf/profile.yml` |

The HDF core sets the framework: a project may not reach more than its
organization allows. Which hosts that is, your organization decides in its
profile.

## Add a host to a project

In a terminal, in the project folder:

```
hdf firewall add https://cdn.example.com/lib.js   # a URL or a host name
hdf firewall list                                  # every host and where it comes from
hdf firewall remove cdn.example.com
```

`hdf firewall add` keeps the host of the URL, checks it against the
organization's profile, adds it to `isolation.network_allowlist` in
`hdf/profile.yml` and writes `.devcontainer/allowlist.txt`. Commit both
files. The agent gets the change at its next start: `hdf agent down`, then
`hdf agent up`.

A host also opens its subdomains: `example.com` opens `cdn.example.com` too.

Only a person changes the list. `hdf firewall add` refuses in a Claude
session (an agent's or the specialist's), and the container mounts
`.devcontainer/allowlist.txt` read-only from the developer's checkout, so
the agent cannot open its own firewall.

You can also edit `isolation.network_allowlist` in `hdf/profile.yml` by
hand. Then run `hdf project init`: `hdf project check` fails until
`.devcontainer/allowlist.txt` matches the profiles.

## What your organization allows

`isolation.network_allowlist` in the organization's profile does two things:
a host opens it for every agent of the organization, and a pattern (`*`)
says which hosts projects may add. It opens nothing itself.

| The organization's profile | Open for every agent | A project may add |
| --- | --- | --- |
| no `isolation.network_allowlist` | nothing | any host |
| `["*"]` | nothing | any host |
| `["*.apps.example.com"]` | nothing | hosts under `apps.example.com` |
| `[fonts.googleapis.com]` | `fonts.googleapis.com` | only that host |
| `["*.apps.example.com", fonts.googleapis.com]` | `fonts.googleapis.com` | hosts under `apps.example.com` |

When the organization does not allow a host, `hdf firewall add` says what it
allows. Ask your organization to add the host, or a pattern for it, to its
profile. A new version of the profile reaches the project through the
organization's pack (`hdf org update`, then its bootstrap skill).

`data.authorized_destinations` (hosts the agent may publish to) is opened
the same way and follows the same rule.

## How it works

At start, the container's entrypoint runs as root once. It reads hdf's base
list and `.devcontainer/allowlist.txt`, adds the forge's, the tracker's and
the project's services, and starts a local DNS that resolves only those
hosts and adds each address it gets to the firewall. The hosts that take a key
of the agent lead to the `hdf-keys` container
([Keys](keys.md#how-the-agent-uses-its-keys)). Then it hands over to
the user `agente`, who has no sudo and runs with `no-new-privileges`, so it
cannot change the firewall, the DNS or the list.

`hdf agent up` runs the project's `prepare` command (`hdf/agent/compose.yml`)
in a container without the firewall or the agent's keys,
before the agent starts: use it to fetch dependencies from hosts the agent itself does not need.
