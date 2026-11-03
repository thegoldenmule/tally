#!/usr/bin/env python3
"""Turn raw C0 capture logs into anonymized fixtures.

    python3 -I make_fixtures.py <logs-dir> <out-dir> <scratch-root> [<transcripts-dir>...]

<logs-dir> holds the per-scenario capture logs written by capture-hook
(one JSON object per line; see capture-hook/main.go). <scratch-root> is the
directory the driver ran in (it is replaced by /Users/me/... paths).
Each *.jsonl in a <transcripts-dir> is sampled (first line of every distinct
(type, subtype) shape, content elided) into <out-dir>/transcript/<same name>.

Each fixture is the hook's stdin payload, verbatim except for anonymization:
field names, order, types and id shapes are preserved. String values that are
long free text (compact summaries, agent results) may be shortened; this is
marked in README.md.
"""
import json
import os
import re
import sys

LOGS, OUT, SCRATCH = sys.argv[1], sys.argv[2], sys.argv[3].rstrip("/")
TRANSCRIPT_DIRS = sys.argv[4:]
HOME = os.path.expanduser("~")
USER = os.path.basename(HOME)


def encode_cwd(p):
    return re.sub(r"[^A-Za-z0-9]", "-", p)


REPOS = SCRATCH + "/repos"


def anonymize_str(s):
    # Encoded project dir names (transcripts, scratchpad_dir).
    for repo in ("acme-api", "acme-web"):
        s = s.replace(encode_cwd(f"{REPOS}/{repo}"), f"-Users-me-src-{repo}")
        s = s.replace(encode_cwd(f"/private{REPOS}/{repo}"), f"-Users-me-src-{repo}")
    for prefix in ("/private" + SCRATCH, SCRATCH):
        s = s.replace(prefix + "/repos/", "/Users/me/src/")
        s = s.replace(prefix + "/cap root/bin/", "/Users/me/Library/Application Support/tally-capture/bin/")
        s = s.replace(prefix + "/plugin", "/Users/me/tally-capture/plugin")
        s = s.replace(prefix + "/mkt", "/Users/me/Library/Application Support/tally-capture/claude-marketplace")
        s = s.replace(prefix + "/logs/", "/Users/me/tally-capture/logs/")
        s = s.replace(prefix + "/cfgdir", "/Users/me/.claude-alt")
        s = s.replace(prefix, "/Users/me/tmp")
    s = s.replace(HOME, "/Users/me")
    s = s.replace(USER, "me")
    s = s.replace("thegoldenmule", "acme")
    return s


def anonymize(obj):
    if isinstance(obj, str):
        return anonymize_str(obj)
    if isinstance(obj, list):
        return [anonymize(x) for x in obj]
    if isinstance(obj, dict):
        out = {}
        for k, v in obj.items():
            if k == "CLAUDE_CODE_MESSAGING_TOKEN" and isinstance(v, str):
                v = "0" * len(v)
            elif k in ("accountUuid", "organizationUuid") and isinstance(v, str):
                v = "00000000-0000-4000-8000-00000000000" + ("1" if k == "accountUuid" else "2")
            out[anonymize_str(k)] = anonymize(v)
        return out
    return obj


def load(name):
    recs = []
    with open(os.path.join(LOGS, name)) as f:
        for line in f:
            line = line.strip()
            if line:
                recs.append(json.loads(line, object_pairs_hook=dict))
    return recs


def tag(r):
    a = r["argv"]
    return a[a.index("--tag") + 1] if "--tag" in a else ""


def shorten(p, key, n=600):
    v = p.get(key)
    if isinstance(v, str) and len(v) > n:
        p[key] = v[:n] + " …[shortened for fixture]"


def pick(log, event, n=0, tagv="async", **where):
    hits = []
    for r in load(log):
        p = r.get("stdin") or {}
        if p.get("hook_event_name") != event:
            continue
        if tagv and not tag(r).startswith(tagv):
            continue
        ok = True
        for k, v in where.items():
            if k == "has":
                ok = ok and v in p
            elif k == "lacks":
                ok = ok and v not in p
            else:
                ok = ok and p.get(k) == v
        if ok:
            hits.append(r)
    if len(hits) <= n:
        return None
    return hits[n]


def write(rel, obj):
    path = os.path.join(OUT, rel)
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w") as f:
        json.dump(anonymize(obj), f, indent=2, ensure_ascii=False)
        f.write("\n")
    print("wrote", rel)


# (fixture file, log, event, nth, tag, filters, post-process)
SPECS = [
    ("SessionStart.startup.print.json", "tools.jsonl", "SessionStart", 0, "sync", {}),
    ("SessionStart.startup.interactive.json", "interactive1.jsonl", "SessionStart", 0, "sync", {"source": "startup"}),
    ("SessionStart.resume.json", "continue.jsonl", "SessionStart", 0, "sync", {}),
    ("SessionStart.compact.json", "interactive1.jsonl", "SessionStart", 0, "sync", {"source": "compact"}),
    ("SessionStart.compact.print.json", "compact.jsonl", "SessionStart", 0, "sync", {"source": "compact"}),
    ("SessionStart.clear.json", "interactive1.jsonl", "SessionStart", 0, "sync", {"source": "clear"}),
    ("SessionStart.fork.json", "fork.jsonl", "SessionStart", 0, "sync", {}),
    ("UserPromptSubmit.print.json", "tools.jsonl", "UserPromptSubmit", 0, "async", {}),
    ("UserPromptSubmit.interactive.json", "interactive1.jsonl", "UserPromptSubmit", 0, "async", {}),
    ("Stop.json", "tools.jsonl", "Stop", 0, "async", {}),
    ("Stop.interactive.json", "interactive1.jsonl", "Stop", 0, "async", {}),
    ("StopFailure.model_not_found.json", "stopfailure.jsonl", "StopFailure", 0, "async", {}),
    ("StopFailure.authentication_failed.json", "mkt-run1.jsonl", "StopFailure", 0, "async", {}),
    ("PreToolUse.Read.json", "tools.jsonl", "PreToolUse", 0, "async", {"tool_name": "Read"}),
    ("PostToolUse.Read.json", "tools.jsonl", "PostToolUse", 0, "async", {"tool_name": "Read"}),
    ("PostToolUse.Glob.json", "tools.jsonl", "PostToolUse", 0, "async", {"tool_name": "Glob"}),
    ("PostToolUse.Grep.json", "tools.jsonl", "PostToolUse", 0, "async", {"tool_name": "Grep"}),
    ("PostToolUse.Edit.json", "tools.jsonl", "PostToolUse", 0, "async", {"tool_name": "Edit"}),
    ("PostToolUse.Bash.json", "tools.jsonl", "PostToolUse", 0, "async", {"tool_name": "Bash"}),
    ("PostToolUse.Bash.cd.json", "subagent-cwd.jsonl", "PostToolUse", 0, "async", {"tool_name": "Bash"}),
    ("PostToolUse.Bash.cwd-reset.json", "subagent-cwd.jsonl", "PostToolUse", 3, "async", {"tool_name": "Bash"}),
    ("PostToolUse.Agent.json", "subagent-cwd.jsonl", "PostToolUse", 0, "async", {"tool_name": "Agent"}),
    ("PostToolUse.Glob.in-subagent.json", "subagent-cwd.jsonl", "PostToolUse", 0, "async", {"tool_name": "Glob"}),
    ("PostToolUseFailure.Bash.json", "tools.jsonl", "PostToolUseFailure", 0, "async", {"tool_name": "Bash"}),
    ("PostToolUseFailure.Read.json", "tools.jsonl", "PostToolUseFailure", 0, "async", {"tool_name": "Read"}),
    ("PostToolBatch.json", "tools.jsonl", "PostToolBatch", 0, "async", {}),
    ("PreToolUse.Bash.interrupted.json", "interactive4.jsonl", "PreToolUse", 0, "async", {"tool_name": "Bash"}),
    ("SubagentStart.Explore.json", "subagent-cwd.jsonl", "SubagentStart", 0, "async", {}),
    ("SubagentStop.Explore.json", "subagent-cwd.jsonl", "SubagentStop", 0, "async", {}),
    ("SubagentStop.internal-compact.json", "compact.jsonl", "SubagentStop", 0, "async", {}),
    ("SubagentStop.internal-after-turn.json", "interactive1.jsonl", "SubagentStop", 0, "async", {}),
    ("PreCompact.manual.json", "interactive1.jsonl", "PreCompact", 0, "async", {}),
    ("PostCompact.manual.json", "interactive1.jsonl", "PostCompact", 0, "async", {}),
    ("CwdChanged.json", "cwd-settings.jsonl", "CwdChanged", 0, "async", {}),
    ("CwdChanged.other-repo.json", "cwd-settings.jsonl", "CwdChanged", 1, "async", {}),
    ("Notification.permission_prompt.json", "interactive2.jsonl", "Notification", 0, "async", {"notification_type": "permission_prompt"}),
    ("Notification.idle_prompt.json", "interactive2.jsonl", "Notification", 0, "async", {"notification_type": "idle_prompt"}),
    ("PermissionRequest.Bash.json", "interactive2.jsonl", "PermissionRequest", 0, "async", {}),
    ("SessionEnd.other.print.json", "tools.jsonl", "SessionEnd", 0, "async", {}),
    ("SessionEnd.clear.json", "interactive1.jsonl", "SessionEnd", 0, "sync", {"reason": "clear"}),
    ("SessionEnd.prompt_input_exit.slash-exit.json", "interactive1.jsonl", "SessionEnd", 0, "sync", {"reason": "prompt_input_exit"}),
    ("SessionEnd.prompt_input_exit.ctrl-d.json", "interactive4.jsonl", "SessionEnd", 0, "sync", {"reason": "prompt_input_exit"}),
    ("SessionEnd.other.ctrl-c.json", "interactive2.jsonl", "SessionEnd", 0, "sync", {}),
    ("SessionEnd.other.terminal-closed.json", "interactive3.jsonl", "SessionEnd", 0, "sync", {}),
    ("SessionStart.resume.interactive.json", "interactive3.jsonl", "SessionStart", 0, "sync", {}),
    ("PermissionRequest.Bash.addRules.json", "interactive3.jsonl", "PermissionRequest", 0, "async", {}),
]

missing = []
for fname, log, event, n, tg, flt in SPECS:
    if not os.path.exists(os.path.join(LOGS, log)):
        missing.append(f"{fname} (no {log})")
        continue
    r = pick(log, event, n, tg, **flt)
    if r is None:
        missing.append(f"{fname} (no match in {log})")
        continue
    p = dict(r["stdin"])
    for k in ("compact_summary", "last_assistant_message"):
        shorten(p, k)
    if isinstance(p.get("tool_response"), dict) and p.get("tool_name") == "Agent":
        tr = dict(p["tool_response"])
        if isinstance(tr.get("content"), list):
            tr["content"] = [
                {**c, "text": (c.get("text", "")[:300] + " …[shortened for fixture]")} if isinstance(c, dict) and len(c.get("text", "")) > 300 else c
                for c in tr["content"]
            ]
        p["tool_response"] = tr
    write(fname, p)

# Environment / argv observations: one sample per run mode.
ENV_SPECS = [
    ("env/print-mode.json", "tools.jsonl", "SessionStart", "sync"),
    ("env/interactive.json", "interactive1.jsonl", "SessionStart", "sync"),
    ("env/installed-plugin.json", "mkt-run3-bumped.jsonl", "SessionStart", "sync"),
    ("env/subagent-tool.json", "subagent-cwd.jsonl", "PostToolUse", "async"),
]
for fname, log, event, tg in ENV_SPECS:
    if not os.path.exists(os.path.join(LOGS, log)):
        missing.append(f"{fname} (no {log})")
        continue
    r = pick(log, event, 0, tg)
    if r is None:
        missing.append(f"{fname} (no match)")
        continue
    claude_keys = [k for k in r["env_keys_all"] if k.startswith("CLAUDE") or k in ("AI_AGENT",)]
    write(fname, {
        "hook_event_name": event,
        "argv": r["argv"],
        "proc_cwd": r["proc_cwd"],
        "env": {k: v for k, v in r["env"].items() if not k.startswith("CAPTURE_")},
        "claude_env_keys": claude_keys,
    })

# Transcript samples: one line per (type, subtype), large/secret values elided.
ELIDE = {"params", "base", "tail", "hash", "message_blob", "shape", "requestDigest", "content", "lastPrompt"}


def elide(obj, depth=0):
    if isinstance(obj, dict):
        out = {}
        for k, v in obj.items():
            if k in ELIDE and depth == 0 and k != "message":
                out[k] = "<elided>" if not isinstance(v, (int, float, bool)) else v
            elif k == "message" and isinstance(v, dict):
                m = dict(v)
                c = m.get("content")
                if isinstance(c, str):
                    m["content"] = "<user prompt text>"
                elif isinstance(c, list):
                    nc = []
                    for b in c:
                        if not isinstance(b, dict):
                            continue
                        b = dict(b)
                        if "text" in b:
                            b["text"] = "<text>"
                        if "thinking" in b:
                            b["thinking"] = "<thinking>"
                        if "signature" in b:
                            b["signature"] = "<sig>"
                        if "input" in b:
                            b["input"] = {kk: "<…>" for kk in b["input"]} if isinstance(b["input"], dict) else "<…>"
                        if "content" in b:
                            b["content"] = "<tool result>"
                        nc.append(b)
                    m["content"] = nc
                out[k] = m
            elif k == "message" and isinstance(v, str):
                out[k] = "<elided>"
            elif k in ("toolUseResult", "attachment", "rendered", "modelUsage", "hookInfos", "wireToolInputs"):
                out[k] = "<elided>" if v not in (None, [], {}) else v
            else:
                out[k] = v
        return out
    return obj


for tdir in TRANSCRIPT_DIRS:
    for fn in sorted(os.listdir(tdir)):
        if not fn.endswith(".jsonl"):
            continue
        seen = {}
        with open(os.path.join(tdir, fn)) as f:
            for line in f:
                try:
                    o = json.loads(line)
                except ValueError:
                    continue
                key = (o.get("type"), o.get("subtype"), "promptSource" in o, "toolUseResult" in o)
                if key not in seen:
                    seen[key] = elide(o)
        out = os.path.join(OUT, "transcript", fn)
        os.makedirs(os.path.dirname(out), exist_ok=True)
        with open(out, "w") as f:
            for o in seen.values():
                f.write(json.dumps(anonymize(o), ensure_ascii=False) + "\n")
        print("wrote", os.path.relpath(out, OUT))

if missing:
    print("MISSING:", *missing, sep="\n  ")
