# Task telemetry in the tracker's internal notes

Trackers have few statuses and no fields for the HDF states, HP or attempts.
The HDF state machine of each task lives in **internal notes** on the
tracker task, written and read through the tracker's adapter (`hdf task`).
Public comments can reach the client, so telemetry is never public: the
adapter refuses to write a note it cannot keep internal.

The note's own **author** and **date** are the event's actor and timestamp. All
dates are read and reported in the profile's `workflow.timezone`.

Rule numbers refer to the `hdf` core plugin's `core/RULES.md` (HDF v0.10.4).

## Note format

The first line starts with the marker `hdf:v1` and holds `key=value` pairs
separated by spaces. Values have no spaces. Lines after the first are optional
text for people.

```
hdf:v1 event=state_change from=ready to=executing fn=generator attempt=1 rework=false
Inicio de ejecución en el contenedor del agente.
```

Notes without the marker are ignored. A note with the marker that does not parse
is reported and not used.

| Key | Required | Schema field (`hdf` core `telemetry/schema.json`) | Values |
| --- | --- | --- | --- |
| `event` | yes | `event_type` | `start`, `state_change`, `attempt`, `rejection`, `block`, `unblock`, `internal_acceptance`, `verdict`, `cancellation`, `end`, and the release events below |
| `from` | yes (except `start`) | `from_state` | an HDF state (below) |
| `to` | yes | `to_state` | an HDF state |
| `fn` | yes | `agent_function` | `planner`, `generator`, `evaluator`, `specialist` |
| `attempt` | yes | `attempt_id` | 1, 2, ... (increments on each return to `executing`) |
| `rework` | yes | `rework` | `true` when the task returns to `executing` |
| `hp` | on `planning -> ready` and on re-estimation | `hp_estimated` | integer HP from DRIVE |
| `drive` | with `hp` | - | `D3,R2,I2,V4,E3` (DRIVE ratings 1-5) |
| `reason` | on `block`, `rejection`, re-estimation, `cancellation` | `blocker_reason` | short code, e.g. `missing_access`, `criteria_failed`, `scope_change` |
| `evidence` | optional | `evidence_ref` | PR URL, CI run URL or commit |
| `prev` | on the first note of a task that replaces a rejected one | `previous_task_id` | the old ticket, e.g. `ABC-15` |
| `internal` | optional, on the specialist's note that enters `ready`, or on `delivery -> closure` with a `reason` | `internal_task` | `true`: an internal task with no client (below) |
| `qa` | optional, only on the specialist's note that enters `ready` | none (plugin only) | `true`: the criteria are checked in QA; the handoff starts the Evaluator after the merge into the QA branch and the deploy |
| `content` | on release events (below) | `content_id` | commit SHA of the exact evaluated and approved version |
| `approval` | on `approval` | `approval_ref` | link to the approval in the protected control |
| `approver` | optional, on `approval` | `approver_role` | `specialist` or `substitute` |
| `irreversible` | optional, on `approval` | `irreversible` | `true` or `false` |
| `signal` | on `rollback` | `rollback_signal` | identifier of the plan's signal, not its data |
| `target` | on `rollback` | `target_version` | previous version named in the plan |

### Evaluation result (`attempt`)

When the evaluator finishes, it records its result without a state change:

```
hdf task verdict --result pass|fail --evidence <PR or CI URL> --note "<each criterion and its check>"
```

The note is `event=attempt from=evaluating to=evaluating fn=evaluator`, with the
current attempt. Its text (`--note`) is the findings: `hdf task show` prints it
under the result, so the Generator reads what to fix on rework.
`hdf task notes TICKET` prints every HDF note of a task with its text. The core schema has no field for the result, so it goes on
the first text line: `result: pass` or `result: fail`. A note without that
line does not parse. Only the evaluator agent can run the command (the role
comes from the container), and only in `evaluating`. After a `pass` the
command also writes a second note that moves the task to `awaiting_review`
(`fn=evaluator`). After a `fail` the task stays in `evaluating` and the
generator reworks it. `hdf watch` shows the latest result of the current
evaluation.

Fields that come from elsewhere:

- `task_id`: the tracker ticket (e.g. `ABC-15`).
- `project_id`: `workflow.tracker_project_id` in the project profile.
- `timestamp`: the note's date.
- `source`: `tracker`.

## HDF states and who enters them

| HDF state | Who writes the note that enters it |
| --- | --- |
| `backlog` | specialist |
| `planning` | specialist or `planner` |
| `ready` | specialist (approves the plan and the HP) |
| `executing` | `generator` |
| `evaluating` | `evaluator` |
| `awaiting_review` | `evaluator`, only after a `pass` |
| `internal_acceptance` | specialist, when the review starts |
| `delivery` | specialist, at the internal approval (the HP are debited) |
| `verdict` | specialist, with the client's answer (never for an internal task) |
| `closure` | specialist (from `delivery` only for an internal task) |
| `blocked` | whoever finds the blocker |
| `cancelled` | specialist |

The organization profile maps each HDF state to a tracker status
(`workflow.states`); several HDF states can share one status. The
organization's own repository documents its map.

When a transition changes the tracker status, `hdf task move` changes it
too. It writes the note first, then changes the status.

The internal approval in `internal_acceptance -> delivery` is the specialist's
acceptance of the deliverable. It is not the approval of an integration into the
main branch or of a deploy: those are release events (below).

### States hdf adds

HDF v0.10.4 §6 has each profile define its states on the base flow Backlog,
Ready, Executing, Evaluating, internal acceptance, delivery, verdict and
closure. hdf adds `planning`, `awaiting_review` and `cancelled`. Projects
use the organization's map as it is (`workflow.states` is `fixed` in the
core's `profile/strictness.yml`). The core telemetry schema accepts these
states, because `from_state` and `to_state` are free text.

`awaiting_review` splits the wait for the specialist from the review itself:
the task waits in `awaiting_review` and enters `internal_acceptance` only when
the specialist starts reviewing. The WIP includes this queue (§6).

Notes written before this state existed, with `evaluating ->
internal_acceptance`, stay valid when read. New notes must go through
`awaiting_review`.

### Work and waiting time

`hdf watch` splits the time in each state into work and waiting, and shows
both totals:

| Kind | States |
| --- | --- |
| Work | `planning`, `executing`, `evaluating`, `internal_acceptance` |
| Waiting (and for whom) | `backlog`, `ready`, `awaiting_review` (specialist), `delivery` (client; the specialist for an internal task), `blocked` (unblock) |
| Neither | `verdict`, `closure` (records of the client's answer and the end) |

Waiting time is flow time, not effort on the task.

## Valid transitions

```
backlog -> planning -> ready -> executing -> evaluating -> awaiting_review -> internal_acceptance -> delivery -> verdict -> closure
                                   ^             |                                     |
                                   +-------------+-------------------------------------+
                                     rejection (evaluator), returned (specialist)
                                     attempt + 1, rework=true

any state except closure/cancelled -> blocked -> the state it came from
any state except closure          -> cancelled
```

A note for people that keeps the state is `event=remark` (`from` and `to` =
the current state, any function; `fn=specialist` only from a person). It
corrects or adds to the record, also after `closure`: `hdf task remark
--note "..." TICKET`. `hdf task show` and `hdf task notes` print it.

When the person who executes a task is away, the specialist reassigns it:
`hdf task move --fn specialist --reason reassigned TICKET ready`
(`executing -> ready`, `state_change`, same attempt; the task keeps its
`internal` and `qa` marks). Then `hdf agent run` starts from `ready`.

When QA does not have the revision yet, the Evaluator does not record a
verdict: it moves the task to `blocked` with reason `qa_not_deployed`. Its
next run unblocks it (`blocked -> evaluating`, written by the evaluator).

When the Evaluator cannot open QA at all (QA refuses it or does not answer),
it does not record a verdict either: it moves the task to `blocked` with
reason `qa_no_access`, with the result of each criterion it could check. A
person then checks the QA criteria, or gives the Evaluator access. Before an
Evaluator session, `hdf agent run` asks `environments.qa.url` from the agent
container, behind its firewall and with `QA_BASIC_AUTH`, and does not start
when QA does not let the agent in; `--skip-qa-check` starts it anyway.

An internal task has no client: internal development, for example cleaning
data or HDF infrastructure. The specialist marks it when it becomes ready:
`hdf task move --fn specialist --hp 2 --drive D1,R2,I1,V1,E1 --internal
ABC-15 ready`. It goes from `delivery` to `closure`; `verdict` is refused, and
a client task cannot skip `verdict`. `hdf task show` and `hdf watch` say so,
and the task does not count in client acceptance metrics.

When the plan missed it and the task turns out to have no client, the
specialist marks it at the end: `hdf task move --fn specialist --internal
--reason no_client --note "<why>" ABC-15 closure` from `delivery`. The
reason and the note are required; `qa` cannot go there.

```
... -> internal_acceptance -> delivery -> closure      (internal task)
```

A rejection in the client's verdict does not return the task to `executing`
(rule 24). The specialist closes the task (`verdict -> closure`) and opens a
new task whose first note names the old one: `hdf task move --fn specialist
--prev ABC-15 ABC-31 planning`. The cause decides who pays the new task.
Notes written before this rule, with `verdict -> executing`, stay valid when
read.

| Transition | `event` |
| --- | --- |
| first note of a task | `start` |
| `evaluating -> executing` | `rejection` |
| `internal_acceptance -> executing` | `rejection` |
| `* -> blocked` | `block` |
| `blocked -> *` | `unblock` |
| `internal_acceptance -> delivery` | `internal_acceptance` |
| `verdict -> closure` | `verdict` |
| `* -> cancelled` | `cancellation` |
| `* -> closure` (other than from `verdict`; `delivery -> closure` of an internal task) | `end` |
| any other valid transition | `state_change` |

## Flow events (rule 26)

The core schema records each visit to a state, returns, waits and sessions.
The notes above already hold most of them; the rest come from the agent's
activity file (`ACTIVITY.md`).

| Core event | Where it is recorded |
| --- | --- |
| `state_change` | each transition note: its `from` closes one visit and its `to` opens the next |
| `return` | a `rejection` note: the task goes back to an earlier state. One note stands for both events |
| `wait_start`, `wait_end` | entering and leaving a waiting state (table above). `waiting_on_role` comes from the state: `awaiting_review` waits on the specialist, `delivery` on the client, `blocked` on the role in its reason |
| `session_start`, `session_end` | the first line of a session and the `end` line in `.hdf/activity/<ticket>.jsonl` |
| `last_activity` | the last line of that file. With no `end` line the session state is unknown and that line is the last known activity; the visit stays open until the next transition note |

The audience of the flow records, the inactivity interval and the block
categories may still be `REQUIRED` in an organization profile
(`workflow.flow_events`); set them before the flow view is enabled. The
records themselves are still written.

## Release events (rules 6 to 12)

The specialist (or the substitute) approves each integration into the main
branch and each deploy personally, in the protected control, outside the agent's
session. A protected mechanism executes the operation. The agent never approves,
merges or deploys, and never writes these notes.

The record of truth is the protected control or the mechanism. The specialist
copies a reference into the task as an internal note, written as a person
(`fn=specialist`, a note whose author the adapter reports as `human`). The note keeps the state: `from`
and `to` are the current state, and `attempt` is the current attempt. The
release control and mechanism (`release.approval`) may still be `REQUIRED`
in the organization profile: until they are set, integration and deploy wait.

| `event` | When | Needs |
| --- | --- | --- |
| `approval` | the specialist approved the exact version in the protected control | `content`, `approval`; optional `approver`, `irreversible` |
| `approval_invalidated` | the evaluated content changed after the approval (rule 9) | `content` (the version that was approved) |
| `integration` | the mechanism merged the approved version | `content`, `evidence` |
| `deployment` | the mechanism deployed it | `content`, `evidence` |
| `rollback` | the mechanism reverted when the plan's signal was met (rule 11) | `signal`, `target` |
| `correction` | the correction plan of an irreversible action ran (rule 12) | `evidence` |

```
hdf:v1 event=approval from=verdict to=verdict fn=specialist attempt=1 rework=false content=3f2a9c1 approval=https://github.com/o/r/pull/9#pullrequestreview-1 approver=specialist irreversible=false
```

The specialist writes them with `hdf task release`, as a person and outside
the agent's session (the agent container refuses the command):

```
hdf task release --event deployment --content 3f2a9c1 --evidence https://ci.example.test/deploys/7 --note "Release PR merged, 6 CMS rows changed, cache purged, live check done." ABC-15
```

`hdf task show` lists the release events. A release note written by a bot, by
an agent function, or in another state is listed as invalid and not used.

With `workflow.delivery_needs_deployment: true`, an organization whose
`delivery` means "in production" asks for a `deployment` note of the
current attempt before `internal_acceptance -> delivery`. The refusal lists
the plan's release steps (the `Release steps` section of the task
description). A task with nothing to deploy moves with `--reason
no_release`. Without the key (the default), the release can follow the
client's verdict, as the core allows.

## Rules for the agent

1. **Before any work, ask which task.** List the project's tasks that are not
   `done` or `cancelled`, with their current HDF state (from the last note), and
   wait for the person to choose. Do no work without a chosen task.
2. **Read the notes before writing one.** The current state is the `to` of the
   last valid note. Refuse a transition that is not in the table above.
3. **No execution without HP.** `ready -> executing` needs an earlier note with
   `hp`. If there is none, ask for the DRIVE ratings and HP before working.
4. **HP are frozen.** A new `hp` value needs `reason=scope_change` and is written
   by the specialist. An own error does not raise HP.
5. **Notes are internal.** Always `visibility: internal`.
6. **Dates in America/Bogota** in every message and report.
7. **The evaluator records its result** with `hdf task verdict`. A `pass` moves
   the task to `awaiting_review`; the evaluator never moves it any further.
8. **Visual evidence goes on the PR.** For each visual criterion, the generator
   and the evaluator each post their own screenshots, before and after, at
   1280 and 390 px, with `gh pr comment <PR> --body "..." --attach <file>`
   (gh 2.99+; up to 50 files per command). Use a short video for
   interactions. Never attach logs, consoles or anything that shows a secret.
9. **No release actions.** The agent pushes only to the authorized test
   branches and may open a pull request. It never approves, merges, deploys or
   writes a release note (rules 5 to 7).

## Derived times

For each state `S` of a task:

- `S_started_at` = date of a note with `to=S`.
- `S_finished_at` = date of the next note with `from=S`.

Example: `planning_started_at` is the date of the note `to=planning`, and
`planning_finished_at` the date of the note `from=planning to=ready`. When a state
is entered more than once (rework), each visit is a separate interval with its
own `attempt`. Attempt and release notes do not start or end a visit.

## Known limits

- A visit includes the time when nobody worked on the task. Waits are read from
  the state, not from separate `wait_start` and `wait_end` notes, so a wait
  inside a work state (for example the generator waiting for an answer in
  `executing`) is not split out. Use `blocked` for it.
- Session events come from the activity file, which stays on the machine and
  which the agent can change (`ACTIVITY.md`). They are a view aid, not an
  audit record.
- Release notes are written by hand. `hdf` reads them but has no command to
  write them, and does not compare them with GitHub or Coolify.
- Anyone with access can write a note with the marker by hand. A note with
  `fn=specialist` counts only when the tracker records a person as its author
  (the adapter reports its author as `human`); otherwise it is listed as invalid and does not change
  the state. `hdf task move --fn specialist` refuses a bot token (`whoami`), and
  inside the agent container `--fn` must match `HDF_AGENT_ROLE`. A bot can still
  write agent-function notes for another agent; the author shows it.
- When a tracker gets fields for the HDF state, HP and attempts, this format moves
  there and the notes stay as history.
