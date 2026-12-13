#!/usr/bin/env bash
# End-to-end check of `hdf project` and the agent container on a throwaway
# clone of a gosite project. It uses a temporary HOME and HDF_CONFIG_DIR, and
# removes the containers, volumes and network it created.
#
#   ORG_PROFILE=PATH test/e2e.sh GOSITE_PROJECT_DIR [SEED_CONTAINER SEED_DB]
#
# ORG_PROFILE is the organization profile the project copy gets, e.g.
# ~/.config/hdf/plugins/<your organization's plugin>/profile/org-profile.yml
# after hdf org add.
# SEED_CONTAINER (e.g. gosite-mongo) is started only if it was stopped, and
# stopped again at the end.
set -euo pipefail

SRC=${1:?usage: test/e2e.sh GOSITE_PROJECT_DIR [SEED_CONTAINER SEED_DB]}
ORG_PROFILE=${ORG_PROFILE:?set ORG_PROFILE to your organization profile (see the header)}
SEED_CONTAINER=${2:-}
SEED_DB=${3:-}
HERE=$(cd "$(dirname "$0")/.." && pwd)
WORK=$(mktemp -d)
NAME=hdfe2e-site
P=$WORK/$NAME
export DOCKER_CONFIG=${DOCKER_CONFIG:-$HOME/.docker}
export HDF_CONFIG_DIR=$WORK/config
# Infrastructure apart from a real one on this machine.
export HDF_INFRA_PREFIX=hdfe2e
HDF=$HDF_CONFIG_DIR/bin/hdf
# Build with the real HOME (Go caches), then use a throwaway HOME for hdf.
echo "== build and install into $HDF_CONFIG_DIR/bin"
make -C "$HERE" install HDF_CONFIG_DIR="$HDF_CONFIG_DIR" >/dev/null
export HOME=$WORK/home
mkdir -p "$HOME"
failures=0
pass() { echo "PASS  $*"; }
fail() { echo "FAIL  $*"; failures=$((failures + 1)); }
check() { local what=$1 out; shift; if out=$("$@" 2>&1); then pass "$what"; else fail "$what"; printf '      %s\n' "$out" | tail -5; fi; }
check_not() { local what=$1 out; shift; if out=$("$@" 2>&1); then fail "$what"; printf '      %s\n' "$out" | tail -5; else pass "$what"; fi; }

if docker container inspect hdfe2e-agent-mongo >/dev/null 2>&1 || docker network inspect hdfe2e-agents >/dev/null 2>&1; then
  echo "hdfe2e infrastructure left from an earlier run: remove it first. Stop." >&2
  exit 2
fi

seed_was_running=""
cleanup() {
  set +e
  [ -f "$P/.devcontainer/compose.yml" ] && docker compose -f "$P/.devcontainer/compose.yml" down --volumes --remove-orphans >/dev/null 2>&1
  docker rm -f hdfe2e-agent-mongo hdfe2e-agent-redis >/dev/null 2>&1
  docker volume rm -f hdfe2e-agent-mongo-data hdfe2e-agent-redis-data >/dev/null 2>&1
  docker network rm hdfe2e-agents >/dev/null 2>&1
  if [ -n "$SEED_CONTAINER" ] && [ "$seed_was_running" = "false" ]; then docker stop "$SEED_CONTAINER" >/dev/null 2>&1; fi
  chmod -R u+w "$WORK" 2>/dev/null
  rm -rf "$WORK"
}
trap cleanup EXIT

echo "== project copy"
# Only development: the copy must not inherit a work branch of the source.
git clone -q --single-branch --branch development "$SRC" "$P"
cp "$ORG_PROFILE" "$P/hdf/org-profile.yml"
printf 'COCKPIT_SEC_KEY=dev-only-secret\n' > "$P/.env"

echo "== init"
# --name: the project's profile names the real project, whose agent stack may
# run on this machine.
check_not "init refuses while .env is in the folder" "$HDF" project init --dir "$P" --name "$NAME"
# --force: the project may carry an older .devcontainer/ that init keeps otherwise.
# The first init ends "not ready": the agent has no keys yet.
check_not "init is not ready without the agent's keys" "$HDF" project init --dir "$P" --name "$NAME" --move-env --force --agent-auth session
check "init records the agent's Claude access in the project profile" grep -q '^  agent_auth: session' "$P/hdf/profile.yml"
AENV=$HDF_CONFIG_DIR/projects/$NAME/agent.env
# Every empty key: GitHub, the tracker's token (its adapter names it) and Claude.
sed -i '' 's/^\([A-Z_]*_TOKEN\)=$/\1=e2e-not-a-key/' "$AENV"
# The project's branches, unless its profile already names them.
grep -q '^  branches:' "$P/hdf/profile.yml" || sed -i '' '/^github:$/a\
  branches: { work: "feature/*", qa: development }
' "$P/hdf/profile.yml"
check "check passes with keys and branches" "$HDF" project check --dir "$P"
echo "ANTHROPIC_API_KEY=e2e-not-a-key" >> "$AENV"
check_not "with session, an Anthropic key fails the check" "$HDF" project check --dir "$P"
sed -i '' '/^ANTHROPIC_API_KEY=/d' "$AENV"
check "check passes again without the key" "$HDF" project check --dir "$P"
WS=$HDF_CONFIG_DIR/projects/$NAME/workspace
check "the agent works in its own clone" sh -c "grep -qx 'HDF_WORKSPACE=$WS' '$P/.devcontainer/.env' && test -d '$WS/.git'"
check "host sessions run as the specialist" grep -q '"HDF_AGENT_ROLE": "specialist"' "$P/.claude/settings.local.json"
check ".env is a link outside the project" test -L "$P/.env"
check "the developer's compose still reads .env through the link" \
  sh -c "docker compose -f '$P/docker-compose.yml' config 2>/dev/null | grep -q dev-only-secret"
check "work branch" sh -c "[ \"\$(git -C '$P' branch --show-current)\" = feature/hdf-agent ]"
check "credentials outside the repo with mode 0600" sh -c "[ \"\$(stat -f %Lp '$HDF_CONFIG_DIR/projects/$NAME/agent.env')\" = 600 ]"
check "second init ends ready" "$HDF" project init --dir "$P" --name "$NAME"
check_not "second init changes nothing" sh -c "'$HDF' project init --dir '$P' --name '$NAME' | grep -qE '(created|replaced) '"
APP_PORT=$(sed -n 's/^HDF_APP_PORT=//p' "$P/.devcontainer/.env")
CMS_PORT=$(sed -n 's/^HDF_CMS_PORT=//p' "$P/.devcontainer/.env")

if [ -n "$SEED_CONTAINER" ]; then
  echo "== seed from $SEED_CONTAINER/$SEED_DB"
  seed_was_running=$(docker container inspect -f '{{.State.Running}}' "$SEED_CONTAINER")
  [ "$seed_was_running" = "false" ] && docker start "$SEED_CONTAINER" >/dev/null
  for _ in $(seq 1 30); do docker exec "$SEED_CONTAINER" mongosh --quiet --eval 1 >/dev/null 2>&1 && break; sleep 1; done
  check "seed" "$HDF" project seed --dir "$P" --from-container "$SEED_CONTAINER" --db "$SEED_DB"
fi

echo "== agent up (builds the image the first time)"
"$HDF" agent up --dir "$P"
inside() { docker compose -f "$P/.devcontainer/compose.yml" exec -T -u agente agent sh -c "$1"; }
code() { inside "curl -s -o /dev/null -m 8 -w '%{http_code}' $1 || true"; }

echo "== isolation"
check "runs as agente" sh -c "[ \"\$(docker compose -f '$P/.devcontainer/compose.yml' exec -T -u agente agent whoami)\" = agente ]"
# shellcheck disable=SC2016 # expands inside the container
check "PID 1 runs as agente, not root" inside '[ "$(awk "/^Uid:/{print \$2}" /proc/1/status)" = "$(id -u agente)" ]'
check_not "agente cannot change the firewall" inside "iptables -F OUTPUT"
reach() { local c; c=$(code "$2"); if [ "$c" != 000 ]; then pass "$1 ($c)"; else fail "$1"; fi; }
blocked() { local c; c=$(code "$2"); if [ "$c" = 000 ]; then pass "$1"; else fail "$1 (HTTP $c)"; fi; }
reach "GitHub API reachable" https://api.github.com
read -ra TRACKER_HOSTS <<< "$(sed -n 's/^HDF_TRACKER_HOSTS=//p' "$P/.devcontainer/.env")"
for h in "${TRACKER_HOSTS[@]}"; do reach "tracker host $h reachable" "https://$h"; done
# The keys are fake, so the call fails; it must fail at the tracker, not for want of an adapter.
check_not "the tracker adapter is in the container" inside "hdf task list 2>&1 | grep -q 'no adapter'"
blocked "example.com blocked" https://example.com
check "DNS goes through the local dnsmasq" inside "grep -qx 'nameserver 127.0.0.1' /etc/resolv.conf && [ \"\$(ps -o user= -C dnsmasq)\" = hdfdns ]"
check_not "a name off the list does not resolve" inside "getent hosts example.com"
check_not "agente cannot change resolv.conf" inside "echo nameserver 8.8.8.8 >> /etc/resolv.conf"
check "agente cannot query Docker's or an outside DNS" inside "node -e 'const R=require(\"dns\").promises.Resolver;Promise.all([\"127.0.0.11\",\"8.8.8.8\"].map(s=>{const r=new R({timeout:2000,tries:1});r.setServers([s]);return r.resolve4(\"example.com\").then(()=>{throw new Error(s+\" answered\")},()=>0)})).catch(e=>{console.error(e.message);process.exit(1)})'"
# A host that changes address stays reachable: empty the set, then reach it.
docker compose -f "$P/.devcontainer/compose.yml" exec -T -u root agent sh -c 'for ip in $(ipset list hdf-allowed | grep -E "^[0-9]"); do ipset del hdf-allowed "$ip"; done'
reach "GitHub reachable after its addresses left the firewall set" https://github.com
reach "Google Fonts reachable" "https://fonts.googleapis.com/css2?family=Inter"
reach "jsDelivr reachable" https://cdn.jsdelivr.net/gh/Avanxo-Technology/wp-bubble-message@main/whatsapp-bubble.min.js
blocked "analytics blocked (Google Tag Manager)" https://www.googletagmanager.com/gtm.js
blocked "analytics blocked (unpkg)" https://unpkg.com/analytics@0.8.19/dist/analytics.min.js
blocked "the developer's machine blocked (host.docker.internal)" "http://host.docker.internal:$APP_PORT"
check_not "gosite-network services not visible" inside "getent hosts gosite-mongo"
check "the developer's .env is not in the container" inside "! cat /workspace/.env 2>/dev/null"
check_not "agente cannot write .git/hooks" inside "touch /workspace/.git/hooks/hdf-probe"
check "hdf in the container" inside "hdf version"
check "git uses HTTPS and GH_TOKEN for GitHub" inside "[ \"\$(git ls-remote --get-url git@github.com:example/repo.git)\" = https://github.com/example/repo.git ] && git config --system --get-all credential.https://github.com.helper | grep -q 'gh auth git-credential'"
check "git works in the agent's clone" inside "git -C /workspace status --short >/dev/null"
check "PID 1 has agente's HOME" inside "tr '\\0' '\\n' < /proc/1/environ | grep -qx HOME=/home/agente"
check "agent commits under its own name" inside "[ \"\$(git -C /workspace var GIT_AUTHOR_IDENT | cut -d'<' -f1)\" = 'HDF Agent ' ]"
check "task guard blocks without a task" sh -c "docker compose -f '$P/.devcontainer/compose.yml' exec -T -u agente -w /workspace agent hdf task guard; [ \$? -eq 2 ]"
check "Playwright MCP installed" inside "playwright-mcp --help"
check_not "HDF plugins are read-only" inside "touch /opt/hdf/plugins/hdf-probe"
check "hdf-claude loads the hdf and hdf-tools plugins" inside "[ \"\$(hdf-claude plugin list 2>&1 | grep -A3 -E 'hdf(-tools)?@inline' | grep -c 'loaded')\" = 2 ]"
check "task guard hook blocks a tool without a task" sh -c "echo '{\"tool_name\":\"Bash\",\"tool_input\":{\"command\":\"ls\"}}' | docker compose -f '$P/.devcontainer/compose.yml' exec -T -u agente -e CLAUDE_PROJECT_DIR=/workspace agent /opt/hdf/plugins/hdf-tools/scripts/task-guard.sh >/dev/null 2>&1; [ \$? -eq 2 ]"
check "task guard hook lets hdf task through" sh -c "echo '{\"tool_name\":\"Bash\",\"tool_input\":{\"command\":\"hdf task list\"}}' | docker compose -f '$P/.devcontainer/compose.yml' exec -T -u agente -e CLAUDE_PROJECT_DIR=/workspace agent /opt/hdf/plugins/hdf-tools/scripts/task-guard.sh"
check "core guard denies a force push" sh -c "echo '{\"tool_name\":\"Bash\",\"tool_input\":{\"command\":\"git push --force origin x\"}}' | docker compose -f '$P/.devcontainer/compose.yml' exec -T -u agente -e CLAUDE_PROJECT_DIR=/workspace agent /opt/hdf/plugins/hdf/scripts/guard.sh | grep -q '\"permissionDecision\": *\"deny\"'"
check "make and ps on the slim image" inside "make --version >/dev/null && ps -p 1 >/dev/null"

echo "== the agent's site"
inside "cd /workspace && nohup go run ./cmd/server > /tmp/app.log 2>&1 &"
ok=""
for _ in $(seq 1 180); do
  c=$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$APP_PORT/" || true)
  if [ "$c" != 000 ]; then ok=$c; break; fi
  sleep 2
done
if [ "$ok" = 200 ]; then pass "site answers on the Mac at http://localhost:$APP_PORT ($ok)"; else fail "site on the Mac: HTTP ${ok:-none}"; inside "tail -20 /tmp/app.log"; fi
c=$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$CMS_PORT/" || true)
case "$c" in 200|302) pass "CMS answers on the Mac at http://localhost:$CMS_PORT ($c)";; *) fail "CMS on the Mac: HTTP $c";; esac
PREFIX=$(sed -n 's/^HDF_REDIS_KEY_PREFIX=//p' "$AENV")
check "app uses Redis with its own prefix ($PREFIX)" sh -c "
  pw=\$(sed -n 's/^HDF_REDIS_ADMIN_PASSWORD=//p' '$HDF_CONFIG_DIR/infra.env')
  printf 'AUTH hdfadmin %s\nKEYS $PREFIX*\n' \"\$pw\" | docker exec -i hdfe2e-agent-redis redis-cli | grep -q '^$PREFIX'"
check "headless Chromium screenshot visible on the Mac" sh -c "
  docker compose -f '$P/.devcontainer/compose.yml' exec -T -u agente agent sh -c 'mkdir -p /workspace/.hdf/screenshots && chromium --headless --no-sandbox --disable-gpu --screenshot=/workspace/.hdf/screenshots/home.png --window-size=1280,800 http://localhost:8080/ >/dev/null 2>&1'
  test -s '$P/.hdf/screenshots/home.png'"
# The page's scripts from jsDelivr run: the WhatsApp bubble is in the rendered page.
check "the browser runs the page's jsDelivr script" sh -c "
  docker compose -f '$P/.devcontainer/compose.yml' exec -T -u agente agent chromium --headless --no-sandbox --disable-gpu --virtual-time-budget=10000 --dump-dom http://localhost:8080/ 2>/dev/null | grep -q wa-container"
check "screenshots ignored by git" git -C "$P" check-ignore -q .hdf/screenshots/home.png

echo "== down and remove"
check "agent down" "$HDF" agent down --dir "$P"
check "remove" "$HDF" project remove --dir "$P" --drop-data --restore-env --drop-work
check ".env back in the project" sh -c "test -f '$P/.env' && ! test -L '$P/.env' && grep -q dev-only-secret '$P/.env'"

echo
if [ "$failures" -eq 0 ]; then echo "e2e: all checks passed"; else echo "e2e: $failures check(s) failed"; exit 1; fi
