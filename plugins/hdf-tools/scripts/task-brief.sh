#!/usr/bin/env bash
# SessionStart hook: tells Claude which tracker task the session is for and
# how to record its HDF state.
# - Agent container (HDF_AGENT_ROLE set to an agent function): ask which task
#   the session is for, or confirm the chosen one, before any work.
# - Specialist's own sessions (no role, or HDF_AGENT_ROLE=specialist), in an
#   HDF project: the same state machine applies, recorded with --fn specialist,
#   and planning goes through the hdf-plan skill. Nothing is required before
#   work: the specialist may be doing something else.
set -uo pipefail
dir="${CLAUDE_PROJECT_DIR:-.}"
[ -f "$dir/hdf/profile.yml" ] || exit 0
if ! command -v hdf >/dev/null 2>&1; then
  echo "HDF: this is an HDF project, but the hdf command is not in PATH, so tasks, their HDF state and the agents cannot run from this session. Tell the person: install it with \`make install\` in the cli folder of the hdf repository, add ~/.config/hdf/bin to PATH, then start Claude Code again from that terminal (docs/new-machine.md in hdf-claude). Then \`hdf doctor\` checks the machine."
  exit 0
fi
current=$(hdf task current --dir "$dir" 2>/dev/null) || current=""

case "${HDF_AGENT_ROLE:-}" in
"" | specialist)
  if [ -n "$current" ]; then
    echo "HDF: the current task is $current. When the person works on it, run \`hdf task show $current\` first."
  else
    echo "HDF: no task is chosen. When the person names a tracker task (a ticket such as ABC-30), run \`hdf task use <ticket>\` and \`hdf task show <ticket>\`."
  fi
  cat <<'EOF'
Every tracker task follows the HDF state machine, recorded as internal notes on the task (`hdf watch` reads them; plugin telemetry/EVENTS.md). Record each transition when it happens, not afterwards: `hdf task move --fn specialist [flags] <ticket> <state>` (flags before the ticket). It also moves the tracker status; do not change the status with a tracker tool alone.
- Planning, estimating or giving points to a task: use the `hdf-tools:hdf-plan` skill (planning -> ready with DRIVE and HP).
- This session plans, reviews (internal_acceptance, delivery, verdict, closure) and blocks or cancels a task. It does not write the task's code and never moves a task to executing, evaluating or awaiting_review: those are the agents' moves, in the agent container. Tell the person to start the agents with `hdf agent run --task <ticket> --handoff`: the Generator works, then the Evaluator checks (or `hdf agent run --task <ticket> --role evaluator` when the task is in evaluating). For an internal task with no client, mark it at ready with `--internal`: it goes from delivery to closure without a verdict. When the criteria are checked in QA, mark it at ready with `--needs-qa`: the handoff waits for the merge into the QA branch and the deploy. `hdf task notes <ticket>` prints every HDF note (DRIVE, reasons, evidence, findings); `hdf task remark --note "..." <ticket>` adds a correction, also after closure. A task in executing whose person is away is reassigned with `hdf task move --fn specialist --reason reassigned <ticket> ready`, not through blocked. Record each release step as it happens with `hdf task release --event deployment --content <commit> --evidence <URL>` (the person runs it: release notes are never the agent's); a task found to have no client at delivery closes with `--internal --reason no_client --note "..."`.
- Fixing HDF infrastructure (criteria, tests, hdf/, CI, .devcontainer/, CODEOWNERS, root *.md) in this session needs the maintainer exception (rule 19): the person runs `hdf role use maintainer --reason "..."` in their own terminal, never in this session.
- Tracker comments can reach the client: write telemetry only with `hdf task`, never as a comment from a tracker tool.
EOF
  ;;
*)
  if [ -n "$current" ]; then
    echo "HDF: the current task is $current. Run \`hdf task show $current\` and confirm with the person before working. Record transitions with \`hdf task move <state>\`."
  else
    echo "HDF: no task is chosen. Before any work, ask the person which tracker task this session is for (\`hdf task list\`), then run \`hdf task use <ticket>\`. Record transitions with \`hdf task move <state>\`."
  fi
  ;;
esac
