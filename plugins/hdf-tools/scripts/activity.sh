#!/usr/bin/env bash
# Activity hook: in the agent container, appends one line of metadata
# per tool call, subagent and turn end to .hdf/activity/<ticket>.jsonl, for
# `hdf watch`. It records a category and a folder, never a command, a file
# name, a prompt or any content (telemetry/ACTIVITY.md).
# Outside the container (the specialist's own sessions, with no role or
# HDF_AGENT_ROLE=specialist) it does nothing.
# Tool and subagent events run async. Stop and SessionEnd run synchronously:
# a headless run (claude -p) exits right after them and may drop an async
# hook, and hdf watch needs the end to stop showing the agent as working.
set -uo pipefail
case "${HDF_AGENT_ROLE:-}" in "" | specialist) exit 0 ;; esac
dir="${CLAUDE_PROJECT_DIR:-.}"
[ -f "$dir/hdf/profile.yml" ] || exit 0
command -v hdf >/dev/null 2>&1 && command -v jq >/dev/null 2>&1 || exit 0
ticket=$(hdf task current --dir "$dir" 2>/dev/null) || exit 0
[[ "$ticket" =~ ^[A-Za-z][A-Za-z0-9]*-[0-9]+$ ]] || exit 0
input=$(cat)
out="$dir/.hdf/activity"
mkdir -p "$out" 2>/dev/null || exit 0

# Turn end: the session's token count, summed from its transcript. The
# transcript format is internal to Claude Code and may change: when it does
# not parse, no usage is recorded and the rest keeps working.
usage=null
if [ "$(printf '%s' "$input" | jq -r '.hook_event_name // ""')" = Stop ]; then
  tr=$(printf '%s' "$input" | jq -r '.transcript_path // ""')
  if [ -n "$tr" ] && [ -f "$tr" ]; then
    usage=$(jq -R -s -c '
      [split("\n")[] | fromjson? | select(type == "object" and .type == "assistant")
       | .message | select(type == "object" and (.usage | type) == "object")
       | {id: (.id // ""), u: .usage}]
      | (map(select(.id != "")) | group_by(.id) | map(last)) + map(select(.id == ""))
      | if length == 0 then null else
        {in: (map(.u.input_tokens // 0) | add),
         out: (map(.u.output_tokens // 0) | add),
         cache_read: (map(.u.cache_read_input_tokens // 0) | add),
         cache_write: (map(.u.cache_creation_input_tokens // 0) | add)} end
    ' "$tr" 2>/dev/null) || usage=null
    [ -n "$usage" ] || usage=null
  fi
fi

line=$(printf '%s' "$input" | jq -c --arg fn "$HDF_AGENT_ROLE" --arg root "${dir%/}" --argjson usage "$usage" '
  def starts($c; $re): $c | test("(^|[;&|(] *)(" + $re + ")");
  def category:
    (.tool_name // "") as $t |
    if $t == "Bash" then
      (.tool_input.command // "") as $c |
      if starts($c; "go test|tests/run\\.sh|npm (run )?test|pytest") then "test"
      elif starts($c; "go (build|vet|mod|run)|make|gofmt|docker") then "build"
      elif starts($c; "git |gh ") then "git"
      elif starts($c; "hdf ") then "hdf"
      elif starts($c; "curl|wget") then "http"
      elif starts($c; "cat |grep |rg |ls|find |sed -n|head |tail |wc ") then "read"
      else "shell" end
    elif ($t | test("^(Edit|MultiEdit|Write|NotebookEdit)$")) then "edit"
    elif ($t | test("^(Read|Grep|Glob|LS)$")) then "read"
    elif ($t | test("^mcp__playwright")) then "browser"
    elif ($t | test("^(Task|Agent)$")) then "subagent"
    elif ($t | test("^Web")) then "web"
    elif ($t | startswith("mcp__")) then "mcp"
    else "" end;
  # The first two folders of the path, relative to the project; never the
  # file name.
  def area:
    (.tool_input.file_path // .tool_input.notebook_path // .tool_input.path // "") as $p |
    if $p == "" then ""
    else ($p | ltrimstr($root + "/")) as $r |
      if ($r | startswith("/")) then "outside the project"
      elif ((.tool_name // "") | test("^(Grep|Glob|LS)$")) then ($r | split("/") | .[:2] | join("/"))
      else ($r | split("/") | .[:-1] | .[:2] | join("/")) end
    end;
  {"PreToolUse": "pre", "PostToolUse": "post", "PostToolUseFailure": "fail",
   "SubagentStart": "sub_start", "SubagentStop": "sub_stop", "Stop": "stop",
   "SessionEnd": "end"}[.hook_event_name // ""] as $ev
  | if $ev == null then empty else
    {ts: now, ev: $ev, fn: $fn, session: (.session_id // ""), id: (.tool_use_id // .agent_id // ""),
     tool: (.tool_name // ""), cat: category, area: area, ms: (.duration_ms // 0),
     agent: (.agent_type // ""), usage: $usage}
    | with_entries(select(.value != "" and .value != null and .value != 0))
    end
' 2>/dev/null) || exit 0
[ -n "$line" ] || exit 0
# One short line per write: appends from parallel hooks do not interleave.
printf '%s\n' "$line" >>"$out/$ticket.jsonl"
exit 0
