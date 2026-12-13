#!/usr/bin/env bash
# PreToolUse hook: in the agent container (HDF_AGENT_ROLE set to an agent
# function), no tool runs until a tracker task is chosen
# (workflow.require_task_before_work).
# In the specialist's own sessions (no role, or HDF_AGENT_ROLE=specialist for
# the hdf core guard, rule 19) it does nothing.
# The hdf core guard denies pushes to production branches, direct merges and
# approvals (rules 5 to 7).
set -uo pipefail
case "${HDF_AGENT_ROLE:-}" in "" | specialist) exit 0 ;; esac
dir="${CLAUDE_PROJECT_DIR:-.}"
[ -f "$dir/hdf/profile.yml" ] || exit 0
if ! command -v hdf >/dev/null 2>&1; then
  echo "HDF: the hdf CLI is missing in this container; it should be mounted at /usr/local/bin/hdf (hdf project init)." >&2
  exit 2
fi
# Choosing the task itself must stay possible: a single `hdf task ...` command.
input=$(cat)
tool=$(printf '%s' "$input" | jq -r '.tool_name // ""')
cmd=$(printf '%s' "$input" | jq -r '.tool_input.command // ""')
if [ "$tool" = Bash ] && [[ "$cmd" =~ ^hdf\ task\  ]] && [[ ! "$cmd" =~ [\;\&\|\`\$\<\>] ]] && [[ "$cmd" != *$'\n'* ]]; then
  exit 0
fi
hdf task guard --dir "$dir"
