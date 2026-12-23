# Agent activity for `hdf watch`

The HDF state of a task lives in the tracker's internal notes (EVENTS.md). What the
agent does inside one state (its tool calls, subagents and tokens) is written
by the plugin's activity hook (`scripts/activity.sh`) to a local file that
`hdf watch` reads. It is a view aid, not telemetry: it never goes to the tracker.
It is also where the core session events come from (HDF v0.10.4, `core/RULES.md`
rule 26; see "Session events" below).

## Where

`<project>/.hdf/activity/<ticket>.jsonl`, one file per task, one JSON object
per line. In the developer's checkout it is
`.hdf/environments/<id>/activity/`, one folder per agent environment.
`.hdf/` is git-ignored (`hdf project init`). The hook runs only in the
agent container (`HDF_AGENT_ROLE` set to an agent function, not `specialist`)
and only while a task is chosen
(`hdf task use`). Tool and subagent events run `async`: they never slow down or
block the agent. `Stop` and `SessionEnd` run synchronously (10 s limit): a
headless run (`claude -p`) exits right after them and can drop an async hook.

## What a line holds

Metadata only. No command, file name, URL, prompt, tool input or output.

| Key | Meaning |
| --- | --- |
| `ts` | Unix time in seconds (with fraction), when the hook ran |
| `ev` | `pre` (tool starts), `post` (tool ended), `fail` (tool failed), `sub_start`, `sub_stop` (subagent), `stop` (turn ended), `end` (session exited) |
| `fn` | agent function: `generator`, `evaluator`, `planner` |
| `session` | Claude Code session id |
| `id` | tool use id (pairs `pre` with `post`/`fail`); on `sub_start`/`sub_stop` the subagent id |
| `tool` | tool name (`Bash`, `Edit`, `mcp__playwright__browser_navigate`, ...) |
| `cat` | category from the tool and, for `Bash`, the command's first word: `test`, `build`, `git`, `hdf`, `http`, `read`, `shell`, `edit`, `browser`, `subagent`, `web`, `mcp` |
| `area` | first two folders of the file path, relative to the project (`internal/views`); `outside the project` for other paths. Never the file name |
| `ms` | tool duration in milliseconds, as Claude Code reports it |
| `agent` | subagent type, when the event comes from a subagent |
| `usage` | on `stop`: the session's tokens so far (`in`, `out`, `cache_read`, `cache_write`) |

Empty values are left out.

## Session events

The core schema has `session_start`, `session_end` and `last_activity`. They
are read from this file, not written as tracker notes:

| Core event | Line |
| --- | --- |
| `session_start` | the first line with a new `session` |
| `session_end` | an `end` line of that session |
| `last_activity` | the last line of that session |

A session with no `end` line has an unknown session state. Its last line is the
last known activity, and the task's state visit stays open until the next
transition note (EVENTS.md).

## Limits

- Tokens are summed from the session transcript. Claude Code documents that
  format as internal: when it changes, `usage` is no longer written and the
  rest keeps working.
- The agent can write in the project folder, so it can change this file. Use it
  to see what happens, not as an audit record.
- A tool that starts and never ends (a denied call, a killed session) counts as
  running until its session's next `stop` or `end`, or for 15 minutes.
- After a `stop` or `end` with no later call, `hdf watch` shows the agent as
  stopped, and a task in `evaluating` as waiting for the specialist.
- Cost is not shown: prices are not in the profile.
