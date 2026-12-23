# Keys

The agent has its own keys, one set per project. They live in
`~/.config/hdf/projects/<project>/agent.env` (mode 0600), never in git.
`hdf project keys` asks for each one with hidden input and never prints them.
`hdf project keys --all` lets you replace keys that are set.

## The forge's token. GitHub: `GH_TOKEN`

A fine-grained token that you create:

1. Open https://github.com/settings/personal-access-tokens/new
2. Resource owner: the organization. Repository access: only the project's
   repository.
3. Permissions: Contents and Pull requests read and write; Actions, Checks,
   Commit statuses and Metadata read. The Evaluator reads the pull request's
   CI checks (`gh pr checks`) with Checks and Commit statuses read: without
   them it cannot see whether CI passed.
4. If you are not an organization admin, the request waits until an admin
   approves it. Ask one.

## Tracker

The token of the project's agent bot in the tracker. Its adapter names the
variable (for example `HDF_PLANE_TOKEN`) and says where the token comes from:
`hdf project keys` shows both. Often only a tracker administrator creates the
bot and its token. Ask one, then paste it with `hdf project keys`.

## Claude

The project profile says which one (`isolation.agent_auth`):

- `session`: your Claude subscription. Run `claude setup-token` in another
  terminal and paste the token (`CLAUDE_CODE_OAUTH_TOKEN`; one per project,
  revocable on its own). It lasts one year.

  Do not set `ANTHROPIC_API_KEY` with `session`: it bills the Console.
  `hdf project check` fails when it is set.
- `api_key`: the Console key of the client's workspace (`ANTHROPIC_API_KEY`).

## A QA site behind basic auth: `QA_BASIC_AUTH` (optional)

The Evaluator cannot run `curl`: it reads the QA site with its browser. When
the site asks for a user and a password:

1. Set `environments.qa.url` in `hdf/profile.yml` (https), and its host in
   `isolation.network_allowlist`.
2. Add `QA_BASIC_AUTH=user:password` to `agent.env`. `hdf project keys` does
   not ask for it.
3. Run `hdf project init`, then `hdf agent down` and `hdf agent up`.

The site must use the https port (443). The password goes to that site only.
The agent writes the code that runs in QA, and that code receives the
password: use one that opens nothing but QA.

## A key of the project: `isolation.keys`

For another service that the agent uses, such as the API of a QA content
system, name the key and its hosts in `hdf/profile.yml`:

```yaml
isolation:
  network_allowlist: [cms-qa.example.com]
  keys:
    CMS_QA_TOKEN:
      hosts: [cms-qa.example.com]
      header: api-key      # default: Authorization
```

Then run `hdf project init`; it asks for the key. Whoever changes the hosts
decides who receives the key: review that change as you review the allowlist.

The key must be the whole value of that header (after `Bearer` or another
scheme), in an https request on port 443. A key in the address or in the body,
or one that signs requests, does not work. hdf accepts only header names for
keys: a server can repeat another header in its answer, and the agent would
read the key there.

## How the agent uses its keys

The agent cannot read its keys. Its container has a placeholder for each, for
example `GH_TOKEN=hdf-placeholder-GH_TOKEN`. The name of a host that takes a
key leads to a second container, `hdf-keys`, which only the agent reaches. It
replaces the placeholder with the key and sends the request on. It does so only
in the headers `Authorization`, `X-Api-Key` and `Private-Token`, and in the one
that `isolation.keys` names.

| Key | Hosts |
| --- | --- |
| Claude | `api.anthropic.com`, `platform.claude.com` |
| GitHub | `github.com`, `api.github.com`, `uploads.github.com` |
| the tracker's | the hosts its adapter names |
| `QA_BASIC_AUTH` | the host of `environments.qa.url` |
| the project's | the ones in `isolation.keys` |

- On the hosts of Claude, the forge and the tracker, a request with another
  key gets status 403: the agent cannot use somebody else's account there.
- The subdomains of these hosts answer 403, unless they are on the agent's
  list themselves.
- To read these requests, `hdf-keys` makes a certificate authority for each
  environment. The agent's container trusts its certificate; its key stays in
  the memory of `hdf-keys`. A program with a certificate list of its own needs
  `/etc/hdf/keys/ca.crt`, for example Python's `requests`
  (`REQUESTS_CA_BUNDLE`).

What this does not do:

- With `isolation.agent_workspace: checkout` the agent works in your folder. It
  can change `hdf/` and `.devcontainer/`, which decide where the keys go at the
  next start, and git does not show all of these changes. Only `own_clone`
  protects the keys.
- A change to `hdf/` that you merge can send a key to another host. Review it.
- A host that repeats the key in its answer shows it to the agent.
- The agent can still use a key while it works, for all that the key allows.
  Give each key the fewest permissions.
- It looks for other accounts in the usual headers only (`Authorization`,
  `X-Api-Key`, `Private-Token`), not in the address or the body.
- `hdf-keys` and the agent are containers of the same machine and share its
  kernel.

## Your own token (specialist)

`hdf task` on your machine uses your own tracker token, not the bot's. See
step 4 of [New machine](new-machine.md).
