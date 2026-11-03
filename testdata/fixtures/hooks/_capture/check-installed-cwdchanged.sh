#!/bin/bash
# Remaining C0 check (run by a human): does CwdChanged fire for an *installed* user-scope
# plugin, with no settings-level CwdChanged/FileChanged hook? (C0 showed it does not for
# --plugin-dir plugins.) This needs a logged-in Claude, so it uses the REAL user config:
#
#   - backs up ~/.claude/settings.json and ~/.claude/plugins/{installed_plugins,known_marketplaces}.json
#   - adds a local marketplace + installs tally-capture@tally-capture-local (user scope)
#   - runs one `claude -p --model haiku` turn that does `cd sub`
#   - uninstalls, removes the marketplace, diffs against the backups and restores them if they differ
#
# While it runs (~30 s), any *new* Claude session on this machine also loads the capture plugin
# (it only appends to a log file under the work dir). Close other Claude sessions first.
#
#   testdata/fixtures/hooks/_capture/check-installed-cwdchanged.sh
set -u
HERE=$(cd "$(dirname "$0")" && pwd)
W=$(mktemp -d "${TMPDIR:-/tmp}/tally-c0-cwd.XXXXXX"); W=$(cd "$W" && pwd)
CFG=${CLAUDE_CONFIG_DIR:-$HOME/.claude}
B="$W/backup"; mkdir -p "$B" "$W/logs" "$W/bin"
for f in settings.json plugins/installed_plugins.json plugins/known_marketplaces.json; do
  [ -f "$CFG/$f" ] && mkdir -p "$B/$(dirname "$f")" && cp -p "$CFG/$f" "$B/$f"
done
echo "backups in $B"
clean_env() { for v in $(env | sed -n 's/^\(CLAUDE[A-Z_]*\)=.*/\1/p') AI_AGENT; do [ "$v" = CLAUDE_CONFIG_DIR ] || unset "$v"; done; }

go build -C "$HERE/capture-hook" -o "$W/bin/capture-hook" ./main.go || exit 1
M="$W/mkt"; mkdir -p "$M/.claude-plugin"
cat > "$M/.claude-plugin/marketplace.json" <<'EOF'
{ "name": "tally-capture-local", "owner": { "name": "tally" }, "description": "C0 capture (throwaway)",
  "plugins": [ { "name": "tally-capture", "source": "./plugins/tally-capture" } ] }
EOF
"$HERE/render-plugin.sh" "$M/plugins/tally-capture" "$W/bin/capture-hook" "$W/logs/capture.jsonl" 0.0.1
mkdir -p "$W/repo/sub" && ( cd "$W/repo" && git init -q && echo hi > README.md )

( clean_env
  claude plugin marketplace add "$M" --scope user
  claude plugin install tally-capture@tally-capture-local --scope user -y --json
  cd "$W/repo" && claude --model haiku --allowedTools Bash -p "Run Bash: cd sub. Then run Bash: pwd. Then reply done." >/dev/null 2>&1
  sleep 3
  claude plugin uninstall tally-capture@tally-capture-local -s user -y --json
  claude plugin marketplace remove tally-capture-local --scope user )

n=$(grep -c '"hook_event_name\\":\\"CwdChanged' "$W/logs/capture.jsonl")
echo "CwdChanged hook calls from the installed plugin: $n   (0 = plugin-only CwdChanged never fires)"

for f in settings.json plugins/installed_plugins.json plugins/known_marketplaces.json; do
  if [ -f "$B/$f" ] && ! cmp -s "$B/$f" "$CFG/$f"; then
    echo "restoring $CFG/$f (differs from backup):"; diff "$B/$f" "$CFG/$f" | head -20
    cp -p "$B/$f" "$CFG/$f"
  fi
done
claude plugin list --json | grep -q tally-capture && echo "WARNING: tally-capture still listed" || echo "config restored; nothing installed"
echo "logs: $W/logs/capture.jsonl"
