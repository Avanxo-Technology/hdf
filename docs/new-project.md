# New project

For a gosite project that does not have HDF yet. Do [New machine](new-machine.md)
first.

## 1. Work branch

```
cd ~/gosites/<project>
git switch -c feature/hdf-setup
```

Not `main`, not the QA branch, not a branch that deploys to production.

## 2. Profiles

In Claude Code, in the project folder, run your organization's bootstrap skill
(the pack's README names it). It writes `hdf/org-profile.yml` (the
organization's rules), declares the organization's marketplace and plugin in
`.claude/settings.json` (other settings stay), and asks the HDF core to write
the rest. It never overwrites a file. Without such a skill, copy the profile
from the pack (`~/.config/hdf/plugins/<plugin>/profile/org-profile.yml`) and
run the `hdf:hdf-bootstrap` skill.

Then edit `hdf/profile.yml`. Set at least:

```yaml
meta:
  level: project
  name: <project>              # the agent stack takes this name
project:
  stack: gosite                # hdf project init records it when it recognizes the folder
repository:
  repo: <owner>/<repo>
  branches:
    work: ["feature/*", "fix/*"]  # branches the agent may push to
    qa: development               # the QA branch
workflow:
  tracker_project_id: <id>     # the project's id in the tracker
```

The skill lists the other `REQUIRED` values. Do not invent them: the profile
authority sets the ones that are blocked.

## 3. The agent's environment

```
hdf project init --move-env
```

- `--move-env` moves the project's `.env` out of the folder, so the agent
  never sees its secrets. A link keeps your local stack working.

`init` asks how the agent signs in to Claude (`session` for a Claude
subscription, `api_key` for the client's Console key) and records the answer
in `hdf/profile.yml`. At the end it asks for the agent's keys. See
[Keys](keys.md) for where each one comes from. When a key is not ready yet,
press Enter; add it later with `hdf project keys`.

## 4. Commit

Commit `hdf/`, `.devcontainer/`, `.claude/settings.json` and `.gitignore` on the work branch and open a
pull request. `.devcontainer/.env` stays out of git: it has this machine's
ports and paths.

## 5. Start the agent

```
hdf project check          # lists what is missing, if anything
hdf agent up              # builds the image the first time (about 3 GB)
hdf agent shell           # then: hdf-claude
```

With `isolation.agent_auth: session` and no token, sign the agent in once:
`hdf agent login`.

## 6. First task

In Claude Code on your machine: `/hdf-tools:hdf-plan <TICKET>`. Claude
proposes the plan; you approve each step. Then the agent works on it in its
container: `hdf agent up --task <TICKET>`.
