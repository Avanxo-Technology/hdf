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

- `session`: your Claude subscription. Either
  - run `claude setup-token` in another terminal and paste the token
    (`CLAUDE_CODE_OAUTH_TOKEN`; one per project, revocable on its own), or
  - press Enter and sign in inside the container: `hdf agent login`.

  Do not set `ANTHROPIC_API_KEY` with `session`: Claude Code would use the key
  and bill the Console. `hdf project check` fails when it is set.
- `api_key`: the Console key of the client's workspace (`ANTHROPIC_API_KEY`).

## Your own token (specialist)

`hdf task` on your machine uses your own tracker token, not the bot's. See
step 4 of [New machine](new-machine.md).
