# WP mcp-catalog handoff: rules, catalog writes, approval and the review_day prompt

| | |
|---|---|
| Branch | `wp/mcp-catalog`, from `origin/wp/mcp-read` at `050ba3a` (not yet merged; rebase onto main after it lands) |
| Date | 2026-11-13 |
| Local OS | macOS (Darwin 27.2.0 arm64), Go 1.27 |
| Plan | docs/MCP-PLAN.md §12.4 |

## 1. Summary

- **Tools 7 and 20–25** (§5.3), registered from `tools_catalog.go` through `registrars`:
  - `suggest_rule` (R): step 1 of "Remember this". It reads the day, finds the entry or suggestion, and drafts a rule from the evidence under it (`remember.go`). It returns `rule`, `based_on`, `duplicate_of` (an existing rule with the same match and priority) and `create_rule_args`, which are ready to pass to `create_rule` once the user confirms.
  - `create_rule` (C): resolves `match.value` for `repo` and `match.repo` (repo id or name), plus `project` and `task`. `enabled` defaults to true; `test_on` adds `test_rule`'s result for that day. The identical-rule 409 and the invalid-regex 422 come back verbatim.
  - `update_rule` (C, idempotent): `getRule`, ETag, merge of the given fields onto the current rule, then `updateRule` with the full body and `If-Match`. A stale ETag returns the API's 409 text plus "call list_rules again". No delete (decision 7): `enabled: false` disables.
  - `create_project`, `update_project` (C) and `archive_project` (C, idempotent): one tool each for clients, projects and tasks (`kind`, default `project`). `update_project` reads the ETag and sends `If-Match`. `archive_project` with `restore: true` calls the new unarchive endpoints. Both directions read the item back, since archive and unarchive return 204, and report `archived` and `changed`.
  - `set_day_status` (**G**): `approved` reads the day's `entries_hash` and approves; `open` reopens. The API's 409 (stale, already approved, not approved) and 422 (future date) pass through verbatim. It is the only tool with `_meta["anthropic/requiresUserInteraction"]: true`.
- **`review_day(date?)` prompt** (`prompts.go`), worded as in §5.5. It needs no daemon. An invalid date is a JSON-RPC error. It is registered through the same `registrars` (a registrar gets the `*mcp.Server`, so `AddPrompt` works there). The SDK adds the `prompts` capability by itself, even though `server.go` passes an empty `Capabilities`. **`server.go` is unchanged.**
- **`remember.go`**: the Go port of the UI's `ruleFrom` (`ui/src/timeline/SelectionPanel.tsx:226`), with the `dir:` fix. See §4 for how it differs from the UI.

## 2. Files

| File | What |
|---|---|
| `internal/mcpserver/tools_catalog.go` | Tools 7, 20–25; item resolution over `s.catalog` (archived included, for restore); repo resolution; the test-only `catalogPatchHook` |
| `internal/mcpserver/remember.go` | `ruleFrom` (lane or meeting with the largest overlap), `duplicateRule`, the priorities and the "no evidence" text |
| `internal/mcpserver/prompts.go` | The `review_day` prompt |
| `internal/mcpserver/remember_test.go` | `TestRuleFrom`: hand-built vectors |
| `internal/mcpserver/tools_catalog_test.go` | Tool tests against the composed daemon, the `requiresUserInteraction` pin, the prompt test, and privacy probes for every write tool |
| `internal/mcpserver/testdata/tools.golden.json` | Regenerated (`-update`): seven new tools |
| `docs/handoffs/mcp-catalog.md` | This file |

No shared helper (`conn.go`, `errors.go`, `tiers.go`, `resolve.go`, `shape.go`, `times.go`, `server.go`, `gate.go`) was edited. No API, contract or UI change.

## 3. Tests and commands (local macOS)

| What | Result |
|---|---|
| `TestRuleFrom` vectors: repo lane picked by largest overlap (not the longest turn); parallel sessions in one lane counted once; `dir:` lane gives `{kind: dir, value: <path>}`; counted meeting with the largest overlap (declined and all-day ignored), title `regexp.QuoteMeta`'d, ties go to the longer meeting; no evidence (attention only, uncounted, all-day, turns outside); duplicate detection by match (incl. `repo_id`) and priority | pass |
| `TestSuggestRule` (meeting-overlap): repo lane with `duplicate_of` the scenario's repo rule, and its `create_rule_args` refused by `create_rule` as identical; a needs-project meeting suggestion (error without `project`, title rule at 110 with it, no duplicate; after `create_rule`, `duplicate_of` is the new rule); entry evidence and a project override; input errors; no evidence (entry under a declined meeting only) | pass |
| `TestSuggestRuleDir` (rules-config): the `dir:/Users/me/notes` lane gives a dir rule, `duplicate_of` the scenario's dir rule; created at another priority, the API accepts it | pass |
| `TestRuleWrites`: identical-rule 409 and invalid-regex 422 byte-equal to the raw API's problem text; disabled draft → `test_on` (1 meeting, 30 min) → day unchanged → `update_rule enabled:true` → `get_day` shows the 1:1 mapped to INT-MTG; partial updates (priority → ties, project clears task, task resolved in the rule's project, billable, template, clearing); unknown rule 404 verbatim; **stale ETag**: a concurrent PATCH between read and write gives the 409 and the stale write does not land | pass |
| `TestCatalogWriteTools`: create a client, a project under it (code case-insensitive), a task; kinds and input errors; a code clash's 409 verbatim; update (rename, recode, refs replaced, billable, client cleared and set, task by code within project); stale ETag 409; archive / archive again (`changed: false`) / restore / restore again for projects, tasks and clients; archived projects are not rule targets; a restore whose code was taken passes the 409 through; archive prefers the active twin, restore the archived one, both archived is ambiguous; **every** `client/project/task .created/.updated/.archived/.unarchived` event from the tools has `actor=mcp` | pass |
| `TestSetDayStatus`: approve (approved_at in -06:00, correlation_id), `get_day` says approved, approve again 409 verbatim, reopen, reopen again 409 verbatim, **future date 422 verbatim**, bad status; `day.approved` and `day.reopened` have `actor=mcp` | pass |
| `TestRequiresUserInteraction`: the key is the JSON `true` on `set_day_status` and on no other tool | pass |
| `TestReviewDayPrompt`: listed with one optional `date` argument; exact text; today without a date; invalid date errors | pass |
| `TestPrivacyCanary` with the new probes: `suggest_rule` on every suggestion and entry; `create_rule` + `update_rule` with `test_on`; `create_project` ×3, `update_project`, `archive_project` both ways; `set_day_status` approve then reopen. Each probe call must succeed, so the check is not vacuous | pass |
| `go test -race -count=1 ./internal/mcpserver/...` | ok (22.9 s) |
| `task check` | **exit 0**: 65 Go packages ok, `TestLifecycle` pass, vitest 553 passed |
| `GOOS=windows go vet ./...`, `GOOS=linux go vet ./...` | clean |

**Manual smoke** (`task build`, temp data dir, scratch `HOME`): a Python driver piped JSON-RPC to `bin/tally mcp --data-dir <temp>`, keeping stdin open until every response arrived.
- initialize: capabilities `{prompts, tools}`. tools/list: 13 tools; the only `requiresUserInteraction` tool is `set_day_status`. prompts/list: `review_day`; prompts/get returned the §5.5 text.
- The daemon started lazily. `create_project` (client SMOKE, then project SMOKE-P under `smoke`), `create_rule` (dir `/tmp/smoke`, disabled, `test_on` today: 0 matches), `test_rule` on it, `update_rule enabled:true`, `archive_project` and restore (`changed: true` both times), and `list_rules` all succeeded.
- stderr was empty and the exit code 0. `bin/tally stop --data-dir <temp>` printed "tally stopped", and the pid is gone.

## 4. Deviations from the plan, and why

- **`ruleFrom` port differs from the UI on purpose:**
  - The Claude lane is the one whose **turns overlap the item most** (union per lane, so parallel sessions count once), as §5.3 says. The UI takes the lane of the single longest turn.
  - Lane key `dir:<path>` gives `{kind: dir, value: <path>}`. The UI produces `{kind: repo, value: "dir:…"}`, which the API refuses (the `dir:` fix).
  - The meeting is the counted, non-all-day one with the **largest overlap** with the item (ties: the longer meeting), measured like the lanes. §5.3 says "longest overlapping counted meeting"; the UI takes the longest meeting. Overlap keeps both branches consistent and avoids a long meeting that barely touches the item.
  - Only turn blocks count, not attention blocks, as in the UI.
- **`suggest_rule` output adds `create_rule_args`.** It holds the exact `create_rule` arguments for the draft, so the model does not have to translate the `RuleBody` draft. `rule.then` names the project and task as `{id, code, name}`, like `list_rules`.
- **`duplicate_of` ignores the target and the enabled flag.** That is what `createRule` refuses (same match and priority), so a draft for a different project can still be a duplicate.
- **Item selector named `item`, not `id`/`code`** (`update_project`, `archive_project`). `update_project` also takes a new `code`, so one field could not mean both. `item` takes an id or a code. Tasks take an optional `project` to scope the code.
- **`update_rule` and `create_rule` take `test_on`.** The plan has it only on `create_rule`. It is cheap, and it lets the model show the effect of an edit.
- **`update_rule` returns ties inside `rule.ties`**, the same shape as `list_rules`, not a separate top-level `ties`.
- **`update_rule` cannot clear a billable override** back to "project default" (no tri-state input). Use the UI for that, or set `billable` explicitly.
- **`create_project` `billable_default` defaults to true for projects and tasks and false for clients**, mirroring the UI's dialog. The API's own default is false.
- **No `correlation_id` on catalog and rule results.** The catalog API returns none, and undo does not cover them (decision 10). `set_day_status` does return one.
- **`archive_project` output adds `changed`**, which is false when the item was already in the requested state (the API answers 204 either way).
- **Stale-ETag test hook:** `catalogPatchHook` (a `sync.Map` keyed by `*Server`, nil in production) runs between the ETag read and the conditional write. Neither tool takes an `expected_version`, because `list_rules` and `list_projects` show no versions, so a test needs the hook to make the ETag stale.
- **Hint on the rule 409:** a stale `update_rule` appends "the rule changed meanwhile; call list_rules again" after the verbatim text. All other problems are verbatim only.

## 5. [verify]

- None remaining. `requiresUserInteraction` was confirmed before this WP (§6). The golden and `TestRequiresUserInteraction` pin it to `set_day_status`.

## 6. Open questions

- A `calendar_title_regex` draft quotes the title exactly (`^…$`). Recurring meetings whose titles carry dates or numbers will not match the next occurrence. The UI behaves the same; the user can edit the regex before `create_rule`.
- Should `create_project` default a task's `billable_default` to its project's? It currently mirrors the UI (true).

## 7. Notes for the next packages and the merge

- **Rebase onto main after `wp/mcp-read` merges.** `testdata/tools.golden.json` will conflict with `wp/mcp-edit`. Regenerate it (`go test ./internal/mcpserver -run TestToolsGolden -update`) and do not merge it by hand.
- The review fixes on `wp/mcp-read` (`6d5a8f3`) need no change here:
  - `create_rule test_on` calls `s.testRule`, so it gains `test_rule`'s new `timezone` field.
  - No `conn` literal is built here.
  - After the rebase, `shapeItem`'s fresh catalog reload could use `Server.catalogCovering` instead.
- **Privacy probes:** they run after the read probes, in file order. They leave the canary day open, archive and then restore, and create only disabled rules, so later probes (`wp/mcp-edit`'s) see the scenario unchanged, apart from one new client, project and task and two disabled rules.
- **wp/mcp-docs:** the user-guide tool list can take the tool descriptions from the golden. "Remember this" in chat is `suggest_rule`, then confirmation, then `create_rule` (or a disabled draft with `test_on`, then `update_rule enabled:true`).
