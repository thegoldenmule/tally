#!/bin/bash
# C0 capture driver: regenerates testdata/fixtures/hooks from real Claude Code sessions.
#
#   testdata/fixtures/hooks/_capture/run-capture.sh [work-dir]
#
# Requirements: claude (logged in), go, python3, git, expect (for interactive parts).
# Cost: ~a dozen short `--model haiku` turns.
#
# What it touches outside <work-dir>:
#   - transcripts under ~/.claude/projects/<encoded work-dir paths>/ (normal Claude behaviour)
#   - ~/.claude.json gains a project entry + trust flag for <work-dir>/repos/acme-api (interactive runs)
#   - ~/.claude/plugins/data/tally-capture-inline/ (empty; created by --plugin-dir)
#   - the marketplace test uses an isolated CLAUDE_CONFIG_DIR=<work-dir>/cfgdir, never ~/.claude
# Nothing is installed into the real user config.
#
# Skip parts with SKIP_INTERACTIVE=1 or SKIP_MARKETPLACE=1.
set -u
HERE=$(cd "$(dirname "$0")" && pwd)
OUTDIR=${FIXTURES_OUT:-$(cd "$HERE/.." && pwd)}   # FIXTURES_OUT=<dir> to write elsewhere (dry run)
W=${1:-$(mktemp -d "${TMPDIR:-/tmp}/tally-c0.XXXXXX")}
mkdir -p "$W/logs" "$W/prompts" "$W/cap root/bin"
W=$(cd "$W" && pwd)
echo "work dir: $W"
LOG="$W/logs/capture.jsonl"

# --- build + render -------------------------------------------------------
go build -C "$HERE/capture-hook" -o "$W/cap root/bin/capture-hook" ./main.go || exit 1
CAPTURE_EXTRA=1 "$HERE/render-plugin.sh" "$W/plugin" "$W/cap root/bin/capture-hook" "$LOG"
claude plugin validate "$W/plugin" --strict >/dev/null && echo "validate --strict: ok"

# --- repos ----------------------------------------------------------------
mkrepo() { # name remote
  rm -rf "$W/repos/$1"; mkdir -p "$W/repos/$1"
  ( cd "$W/repos/$1" && git init -q -b main && git config user.email me@example.com && git config user.name me &&
    git remote add origin "$2" && mkdir -p sub/deeper && printf '# %s\n\nHello.\n' "$1" > README.md &&
    printf 'package main\n\nfunc main() { println("hi") }\n' > main.go && echo note > sub/notes.txt &&
    git add -A && git commit -qm init )
}
mkrepo acme-api https://example.com/acme/acme-api.git
mkrepo acme-web https://example.com/acme/acme-web.git
( cd "$W/repos/acme-api" && git checkout -qb feature/ABC-123 && echo "// change" >> main.go && git commit -qam "feat: change" )

# --- helpers --------------------------------------------------------------
clean_env() { for v in $(env | sed -n 's/^\(CLAUDE[A-Z_]*\)=.*/\1/p') AI_AGENT; do unset "$v"; done; }
# run <scenario> <cwd> <prompt> [claude args...]   (headless)
run() {
  local sc=$1 dir=$2 prompt=$3; shift 3
  : > "$LOG"
  ( cd "$dir" && clean_env && CAPTURE_SCENARIO=$sc claude --plugin-dir "$W/plugin" --model haiku "$@" -p "$prompt" ) \
    > "$W/logs/$sc.out" 2>&1
  sleep 4   # let async hooks finish
  cp "$LOG" "$W/logs/$sc.jsonl"
  echo "scenario $sc: $(wc -l < "$W/logs/$sc.jsonl") hook calls"
}
sid_of() { python3 -I -c 'import json,sys; print(next(json.loads(l)["stdin"]["session_id"] for l in open(sys.argv[1])))' "$1"; }
API=$W/repos/acme-api

# --- headless scenarios ---------------------------------------------------
run tools "$API" "Do these steps in order, one tool call each, and do not skip any: 1) Read README.md. 2) Use Glob with pattern '**/*.go'. 3) Use Grep for 'println'. 4) Use Edit on README.md to replace 'Hello.' with 'Hello there.'. 5) Run Bash: git status --short. 6) Run Bash: cat does-not-exist.txt (it will fail; that is expected). 7) Read the file /nonexistent/nope.txt (it will fail; expected). Then reply with 'done'." \
  --allowedTools "Read Edit Write Bash Glob Grep"
run subagent-cwd "$API" "Do these steps in order, one tool call each, and do not skip any:
1) Use the Agent tool (subagent_type \"Explore\") with the task: \"List the .go files in this repo using Glob and report their names.\" Wait for it.
2) Run Bash: cd sub
3) Run Bash: pwd
4) Run Bash: cd deeper && pwd
5) Run Bash: cd ../../../acme-web && pwd
6) Run Bash: pwd
Then reply with 'done'." --allowedTools "Read Bash Glob Grep Agent Task"
# CwdChanged only fires when a *settings-level* CwdChanged/FileChanged hook exists (see docs/handoffs/C0.md).
python3 -I - "$W" <<'PY'
import json, sys
w = sys.argv[1]
h = json.load(open(f"{w}/plugin/hooks/hooks.json"))["hooks"]
def mk(ev, tagv):
    x = dict(h["CwdChanged"][0]["hooks"][0]); x["args"] = x["args"][:2] + ["--tag", tagv, "--event", ev]; return x
json.dump({"hooks": {"CwdChanged": [{"hooks": [mk("CwdChanged", "settings")]}]}}, open(f"{w}/settings-hooks.json", "w"), indent=2)
PY
CWD_PROMPT="Do these steps in order, one Bash tool call each, and do not skip any:
1) Run Bash: cd sub
2) Run Bash: pwd
3) Run Bash: cd ../../acme-web && pwd
4) Run Bash: pwd
Then reply with 'done'."
run cwd-plugin-only "$API" "$CWD_PROMPT" --allowedTools Bash --add-dir ../acme-web
run cwd-settings "$API" "$CWD_PROMPT" --allowedTools Bash --add-dir ../acme-web --settings "$W/settings-hooks.json"
run continue "$API" "Reply with just the word ok." --continue
SID=$(sid_of "$W/logs/continue.jsonl")
run compact "$API" "/compact" --resume "$SID"
run fork "$API" "Reply with just the word forked." --resume "$SID" --fork-session
run stopfailure "$API" "Reply with just the word ok." --model claude-nonexistent-model-9

# --- interactive scenarios (expect) ---------------------------------------
if [ "${SKIP_INTERACTIVE:-0}" != 1 ] && command -v expect >/dev/null; then
  cat > "$W/cl.sh" <<EOF
#!/bin/sh
for v in \$(env | sed -n 's/^\(CLAUDE[A-Z_]*\)=.*/\1/p') AI_AGENT; do unset "\$v"; done
exec claude --plugin-dir "$W/plugin" "\$@"
EOF
  chmod +x "$W/cl.sh"
  for n in 1 2 3 4; do
    : > "$LOG"
    W="$W" expect -f "$HERE/interactive$n.exp" > /dev/null 2>&1
    sleep 4
    cp "$LOG" "$W/logs/interactive$n.jsonl"
    echo "interactive$n: $(wc -l < "$W/logs/interactive$n.jsonl") hook calls"
  done
fi

# --- marketplace: load-in-place vs cache (isolated config dir; no auth needed) ----------
if [ "${SKIP_MARKETPLACE:-0}" != 1 ]; then
  M="$W/mkt"; C="$W/cfgdir"; mkdir -p "$M/.claude-plugin" "$C"
  cat > "$M/.claude-plugin/marketplace.json" <<'EOF'
{ "name": "tally-capture-local", "owner": { "name": "tally" }, "description": "C0 capture (throwaway)",
  "plugins": [ { "name": "tally-capture", "source": "./plugins/tally-capture" } ] }
EOF
  render() { CAPTURE_EXTRA=1 "$HERE/render-plugin.sh" "$M/plugins/tally-capture" "$W/cap root/bin/capture-hook" "$W/logs/mkt.jsonl" "$1"; }
  cc() { ( clean_env; CLAUDE_CONFIG_DIR="$C" claude "$@" ); }
  mrun() { : > "$W/logs/mkt.jsonl"; ( cd "$W/repos/acme-web" && cc --model haiku -p "Reply ok" >/dev/null 2>&1 ); sleep 3; cp "$W/logs/mkt.jsonl" "$W/logs/$1.jsonl"; }
  render 0.0.1
  cc plugin marketplace add "$M" --scope user
  cc plugin install tally-capture@tally-capture-local --scope user -y --json
  cc plugin list --json > "$W/logs/plugin-list.json"; cc plugin marketplace list --json > "$W/logs/marketplace-list.json"
  claude plugin validate "$M" --strict >/dev/null && echo "marketplace validate --strict: ok"
  mrun mkt-run1                                   # unauthenticated: hooks still fire, StopFailure authentication_failed
  sed -i.bak 's/"--tag", "sync"/"--tag", "sync-edited-in-place"/' "$M/plugins/tally-capture/hooks/hooks.json"
  mrun mkt-run2-edited
  grep -q edited-in-place "$W/logs/mkt-run2-edited.jsonl" && echo "LOAD-IN-PLACE: edit picked up without reinstall" || echo "CACHED: edit NOT picked up"
  render 0.0.2; mrun mkt-run3-bumped
  cc plugin list --json > "$W/logs/plugin-list.bumped.json"
  cc plugin uninstall tally-capture@tally-capture-local -s user -y --json
  cc plugin marketplace remove tally-capture-local --scope user
fi

# --- fixtures -------------------------------------------------------------
# Transcript samples: the print-mode subagent session (+ its subagent file) and interactive session 1.
mkdir -p "$W/tsel"
tp() { python3 -I -c 'import json,sys; print(next(json.loads(l)["stdin"]["transcript_path"] for l in open(sys.argv[1])))' "$1"; }
T1=$(tp "$W/logs/subagent-cwd.jsonl"); cp "$T1" "$W/tsel/print-subagent-cwd.jsonl"
for f in "${T1%.jsonl}"/subagents/*.jsonl; do [ -f "$f" ] && cp "$f" "$W/tsel/print-subagent-cwd.subagent-Explore.jsonl"; done
[ -f "$W/logs/interactive1.jsonl" ] && cp "$(tp "$W/logs/interactive1.jsonl")" "$W/tsel/interactive-compact-clear.jsonl"
python3 -I "$HERE/make_fixtures.py" "$W/logs" "$OUTDIR" "$W" "$W/tsel"
echo "done; raw logs in $W/logs"
