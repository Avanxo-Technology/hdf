#!/usr/bin/env bash
# End-to-end check of `hdf project` and the agent container, on a copy of
# testdata/e2e-project (a small Node app with a Redis service). It uses a
# temporary HOME and HDF_CONFIG_DIR, and removes the containers, volumes and
# images it created. Needs Go, git and a running container engine.
#
#   [ORG_PROFILE=PATH] test/e2e.sh
#
# ORG_PROFILE replaces the project's organization profile, e.g. your
# organization's after hdf org add. Its tracker adapter must come with hdf.
set -euo pipefail

HERE=$(cd "$(dirname "$0")/.." && pwd)
WORK=$(mktemp -d)
NAME=hdfe2e-app
P=$WORK/$NAME
export DOCKER_CONFIG=${DOCKER_CONFIG:-$HOME/.docker}
export HDF_CONFIG_DIR=$WORK/config
HDF=$HDF_CONFIG_DIR/bin/hdf
COMPOSE="$P/.devcontainer/compose.yml"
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

if docker compose -p "hdf-$NAME" ps -q 2>/dev/null | grep -q .; then
  echo "an hdf-$NAME stack is left from an earlier run: docker compose -p hdf-$NAME down --volumes. Stop." >&2
  exit 2
fi

cleanup() {
  set +e
  [ -f "$COMPOSE" ] && docker compose -f "$COMPOSE" down --volumes --remove-orphans >/dev/null 2>&1
  docker image rm "hdf-agent-$NAME" >/dev/null 2>&1
  chmod -R u+w "$WORK" 2>/dev/null
  rm -rf "$WORK"
}
trap cleanup EXIT

echo "== project copy"
cp -R "$HERE/testdata/e2e-project" "$P"
[ -n "${ORG_PROFILE:-}" ] && cp "$ORG_PROFILE" "$P/hdf/org-profile.yml"
printf 'DEV_SECRET=dev-only-secret\n' > "$P/.env"
printf '.env\n' > "$P/.gitignore"
git -C "$P" init -q -b main
git -C "$P" add -A
git -C "$P" -c user.email=e2e@example.test -c user.name=e2e commit -qm "e2e project"
git -C "$P" remote add origin https://github.com/example/hdfe2e-app.git

echo "== init"
check_not "init refuses while .env is in the folder" "$HDF" project init --dir "$P"
# The first init ends "not ready": the agent has no keys yet.
check_not "init is not ready without the agent's keys" "$HDF" project init --dir "$P" --move-env --agent-auth session
AENV=$HDF_CONFIG_DIR/projects/$NAME/agent.env
# Every empty key: the forge's, the tracker's (its adapter names it) and Claude's.
perl -pi -e 's/^([A-Z_]*_TOKEN)=$/$1=e2e-not-a-key/' "$AENV"
check "check passes with the keys" "$HDF" project check --dir "$P"
echo "ANTHROPIC_API_KEY=e2e-not-a-key" >> "$AENV"
check_not "with session, an Anthropic key fails the check" "$HDF" project check --dir "$P"
perl -ni -e 'print unless /^ANTHROPIC_API_KEY=/' "$AENV"
check "check passes again without the key" "$HDF" project check --dir "$P"
WS=$HDF_CONFIG_DIR/projects/$NAME/workspace
check "the agent works in its own clone" sh -c "grep -qx 'HDF_WORKSPACE=$WS' '$P/.devcontainer/.env' && test -d '$WS/.git'"
check "host sessions run as the specialist" grep -q '"HDF_AGENT_ROLE": "specialist"' "$P/.claude/settings.local.json"
check ".env is a link outside the project" test -L "$P/.env"
check "the developer's compose still reads .env through the link" \
  sh -c "docker compose -f '$P/docker-compose.yml' config 2>/dev/null | grep -q dev-only-secret"
check "work branch" sh -c "[ \"\$(git -C '$P' branch --show-current)\" = feature/hdf-agent ]"
check "keys outside the repo with mode 0600" sh -c "find '$AENV' -perm 0600 | grep -q ."
check "second init ends ready" "$HDF" project init --dir "$P"
check_not "second init changes nothing" sh -c "'$HDF' project init --dir '$P' | grep -qE '(created|replaced) '"
APP_PORT=$(sed -n 's/^HDF_APP_PORT=//p' "$P/.devcontainer/.env")

echo "== firewall"
check "hdf firewall add takes a URL and writes the project profile" sh -c "'$HDF' firewall add https://registry.npmjs.org/left-pad --dir '$P' && grep -q 'registry.npmjs.org' '$P/hdf/profile.yml' && grep -qx registry.npmjs.org '$P/.devcontainer/allowlist.txt'"
check "hdf firewall list names each host and where it comes from" sh -c "'$HDF' firewall list --dir '$P' | grep -E 'registry.npmjs.org +project profile' && '$HDF' firewall list --dir '$P' | grep -E 'api.anthropic.com +hdf'"
check "check passes after hdf firewall add" "$HDF" project check --dir "$P"

echo "== agent up (builds the images the first time)"
"$HDF" agent up --dir "$P"
inside() { docker compose -f "$COMPOSE" exec -T -u agente agent sh -c "$1"; }
code() { inside "curl -s -o /dev/null -m 8 -w '%{http_code}' $1 || true"; }
reach() { local c; c=$(code "$2"); if [ "$c" != 000 ]; then pass "$1 ($c)"; else fail "$1"; fi; }
blocked() { local c; c=$(code "$2"); if [ "$c" = 000 ]; then pass "$1"; else fail "$1 (HTTP $c)"; fi; }

echo "== the project's files"
check "prepare ran before up, into the agent's volume" inside "grep -qx prepared /home/agente/.npm/prepared"
check "the project's environment reaches the agent" inside "[ \"\$REDIS_HOST\" = cache ] && [ \"\$APP_URL\" = http://localhost:$APP_PORT ]"
check "the project's service resolves by name" inside "getent hosts cache"
check "seed" "$HDF" project seed --dir "$P" e2e-value
check "seed wrote into the project's service" sh -c "[ \"\$(docker compose -f '$COMPOSE' exec -T cache redis-cli GET seeded | tr -d '\\r')\" = e2e-value ]"

echo "== isolation"
check "runs as agente" sh -c "[ \"\$(docker compose -f '$COMPOSE' exec -T -u agente agent whoami)\" = agente ]"
# shellcheck disable=SC2016 # expands inside the container
check "PID 1 runs as agente, not root" inside '[ "$(awk "/^Uid:/{print \$2}" /proc/1/status)" = "$(id -u agente)" ]'
check_not "agente cannot change the firewall" inside "iptables -F OUTPUT"
check "the entrypoint is hdf's, mounted read-only" inside "awk '\$5 == \"/usr/local/bin/hdf-entrypoint.sh\" { print \$6 }' /proc/self/mountinfo | grep -q '^ro'"
check_not "root in the container cannot change the entrypoint" sh -c "docker compose -f '$COMPOSE' exec -T -u root agent sh -c 'echo x >> /usr/local/bin/hdf-entrypoint.sh'"
reach "GitHub API reachable" https://api.github.com
read -ra TRACKER_HOSTS <<< "$(sed -n 's/^HDF_TRACKER_HOSTS=//p' "$P/.devcontainer/.env")"
for h in "${TRACKER_HOSTS[@]}"; do reach "tracker host $h reachable" "https://$h"; done
# The keys are fake, so the call fails; it must fail at the tracker, not for want of an adapter.
check_not "the tracker adapter is in the container" inside "hdf task list 2>&1 | grep -q 'no adapter'"
reach "a host of the project profile reachable (jsDelivr)" https://cdn.jsdelivr.net/npm/left-pad@1.3.0/package.json
reach "a host added with hdf firewall add reachable" https://registry.npmjs.org/left-pad
check_not "agente cannot change the firewall list" inside "echo example.com >> /etc/hdf/allowlist.txt"
check_not "root in the container cannot change the firewall list" sh -c "docker compose -f '$COMPOSE' exec -T -u root agent sh -c 'echo example.com >> /etc/hdf/allowlist.txt'"
check "hdf firewall refuses inside the agent's container" sh -c "docker compose -f '$COMPOSE' exec -T -u agente -w /workspace agent hdf firewall add example.com 2>&1 | grep -q 'outside Claude sessions'"
blocked "example.com blocked" https://example.com
blocked "a host off every list blocked (Google Fonts)" "https://fonts.googleapis.com/css2?family=Inter"
check "DNS goes through the local dnsmasq" inside "grep -qx 'nameserver 127.0.0.1' /etc/resolv.conf && [ \"\$(ps -o user= -C dnsmasq)\" = hdfdns ]"
check_not "a name off the list does not resolve" inside "getent hosts example.com"
check_not "agente cannot change resolv.conf" inside "echo nameserver 8.8.8.8 >> /etc/resolv.conf"
check "agente cannot query Docker's or an outside DNS" inside "node -e 'const R=require(\"dns\").promises.Resolver;Promise.all([\"127.0.0.11\",\"8.8.8.8\"].map(s=>{const r=new R({timeout:2000,tries:1});r.setServers([s]);return r.resolve4(\"example.com\").then(()=>{throw new Error(s+\" answered\")},()=>0)})).catch(e=>{console.error(e.message);process.exit(1)})'"
# A host that changes address stays reachable: empty the set, then reach it.
docker compose -f "$COMPOSE" exec -T -u root agent sh -c 'for ip in $(ipset list hdf-allowed | grep -E "^[0-9]"); do ipset del hdf-allowed "$ip"; done'
reach "GitHub reachable after its addresses left the firewall set" https://github.com
blocked "the developer's machine blocked (host.docker.internal)" "http://host.docker.internal:$APP_PORT"
check "the developer's .env is not in the container" inside "! cat /workspace/.env 2>/dev/null"
check_not "agente cannot write .git/hooks" inside "touch /workspace/.git/hooks/hdf-probe"
check "hdf in the container" inside "hdf version"
check "git uses HTTPS and GH_TOKEN for GitHub" inside "[ \"\$(git ls-remote --get-url git@github.com:example/repo.git)\" = https://github.com/example/repo.git ] && git config --system --get-all credential.https://github.com.helper | grep -q 'gh auth git-credential'"
check "git works in the agent's clone" inside "git -C /workspace status --short >/dev/null"
check "PID 1 has agente's HOME" inside "tr '\\0' '\\n' < /proc/1/environ | grep -qx HOME=/home/agente"
check "agent commits under its own name" inside "[ \"\$(git -C /workspace var GIT_AUTHOR_IDENT | cut -d'<' -f1)\" = 'HDF Agent ' ]"
check "task guard blocks without a task" sh -c "docker compose -f '$COMPOSE' exec -T -u agente -w /workspace agent hdf task guard; [ \$? -eq 2 ]"
check "Playwright MCP installed" inside "playwright-mcp --help"
check "without QA_BASIC_AUTH the browser has no credentials" inside "[ \"\$(cat /etc/hdf/playwright.json)\" = '{}' ]"
check "QA_BASIC_AUTH goes to the browser for the QA origin only" sh -c "docker compose -f '$COMPOSE' run --rm --no-deps -T -e QA_BASIC_AUTH='qa:p:w d' -e HDF_QA_ORIGIN=https://qa.example.test agent jq -e '.browser.contextOptions.httpCredentials == {username: \"qa\", password: \"p:w d\", origin: \"https://qa.example.test\"}' /etc/hdf/playwright.json"
check "QA_BASIC_AUTH without a QA origin is not used" sh -c "docker compose -f '$COMPOSE' run --rm --no-deps -T -e QA_BASIC_AUTH='qa:pw' -e HDF_QA_ORIGIN= agent jq -e '. == {}' /etc/hdf/playwright.json"
check_not "agente cannot change the browser's settings" inside "echo '{}' > /etc/hdf/playwright.json"
check_not "HDF plugins are read-only" inside "touch /opt/hdf/plugins/hdf-probe"
check "hdf-claude loads the hdf and hdf-tools plugins" inside "[ \"\$(hdf-claude plugin list 2>&1 | grep -A3 -E 'hdf(-tools)?@inline' | grep -c 'loaded')\" = 2 ]"
check "task guard hook blocks a tool without a task" sh -c "echo '{\"tool_name\":\"Bash\",\"tool_input\":{\"command\":\"ls\"}}' | docker compose -f '$COMPOSE' exec -T -u agente -e CLAUDE_PROJECT_DIR=/workspace agent /opt/hdf/plugins/hdf-tools/scripts/task-guard.sh >/dev/null 2>&1; [ \$? -eq 2 ]"
check "task guard hook lets hdf task through" sh -c "echo '{\"tool_name\":\"Bash\",\"tool_input\":{\"command\":\"hdf task list\"}}' | docker compose -f '$COMPOSE' exec -T -u agente -e CLAUDE_PROJECT_DIR=/workspace agent /opt/hdf/plugins/hdf-tools/scripts/task-guard.sh"
check "core guard denies a force push" sh -c "echo '{\"tool_name\":\"Bash\",\"tool_input\":{\"command\":\"git push --force origin x\"}}' | docker compose -f '$COMPOSE' exec -T -u agente -e CLAUDE_PROJECT_DIR=/workspace agent /opt/hdf/plugins/hdf/scripts/guard.sh | grep -q '\"permissionDecision\": *\"deny\"'"
check "make and ps on the slim image" inside "make --version >/dev/null && ps -p 1 >/dev/null"

echo "== the agent's app"
inside "cd /workspace && nohup node server.js > /tmp/app.log 2>&1 &"
ok=""
for _ in $(seq 1 30); do
  ok=$(curl -s -m 3 "http://127.0.0.1:$APP_PORT/" || true)
  [ -n "$ok" ] && break
  sleep 1
done
if [ "$ok" = "ok redis" ]; then pass "app answers on this machine at http://localhost:$APP_PORT and reaches its Redis"; else fail "app on this machine: '${ok:-no answer}'"; inside "tail -20 /tmp/app.log"; fi
check "headless Chromium screenshot visible on this machine" sh -c "
  docker compose -f '$COMPOSE' exec -T -u agente agent sh -c 'mkdir -p /workspace/.hdf/screenshots && chromium --headless --no-sandbox --disable-gpu --screenshot=/workspace/.hdf/screenshots/home.png --window-size=1280,800 http://localhost:8080/ >/dev/null 2>&1'
  test -s '$P/.hdf/screenshots/home.png'"
check "screenshots ignored by git" git -C "$P" check-ignore -q .hdf/screenshots/home.png

echo "== down and remove"
check "agent down" "$HDF" agent down --dir "$P"
check "remove" "$HDF" project remove --dir "$P" --drop-data --restore-env --drop-work
check ".env back in the project" sh -c "test -f '$P/.env' && ! test -L '$P/.env' && grep -q dev-only-secret '$P/.env'"
check_not "the stack's volumes are gone" sh -c "docker volume ls -q | grep -q '^hdf-$NAME'"

echo
if [ "$failures" -eq 0 ]; then echo "e2e: all checks passed"; else echo "e2e: $failures check(s) failed"; exit 1; fi
