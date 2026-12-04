---
name: foreman-submit
description: Submit a requirement to foreman and follow it up. Use when asked to "submit a requirement to foreman", "send this to foreman", "file a foreman requirement", "投需求", "给 foreman 提需求", or when a foreman inbox draft was rejected.
---

# Submit a requirement to foreman

Foreman builds a requirement end to end from one JSON file, the draft. You write the draft, drop it in the inbox, then watch it until it is merged or handed back. A rejected draft is yours to fix and resubmit.

## Setup

- `$FOREMAN_HOME` must be set. If it is not, ask the owner for it.
- One requirement is one behavior change. Split anything bigger before writing (limits below).
- Copy [example-draft.json](example-draft.json) (size m) or [example-single-step.json](example-single-step.json) (size s) and edit it. Both pass the validator as shipped.

## Draft fields

`draft.json` is strict: unknown fields and trailing text are rejected. Every field below is required unless marked optional.

| Field | Rule |
|---|---|
| `schema_version` | `1` |
| `req_id` | `R-<project>-<n>`, `<project>` is a project foreman manages, `<n>` unused. Take the next number after the highest in `foreman status`, `inbox/done/` and `inbox/rejected/`. A rejected draft never stored its id, so reuse that id when resubmitting. |
| `ready` | `true` |
| `open_questions` | `[]`. Ask the owner first; submit only when nothing is open. |
| `size` | `s`, `m` or `l`. `s` = one small change; the rest are built as one session. |
| `single_step` | Object when `size` is `s`, otherwise `null`. See Size s. |
| `kind` | One of `behavior`, `refactor`, `migration`. Never mix them in one requirement. |
| `layers` | 1 or 2 distinct names of layers touched (data model, compute, API, page). 3 or more: split by layer. |
| `est_lines` | Positive integer, estimated non-test lines. Over 800 is rejected; 400 to 800 is accepted and recorded as large. |
| `priority` | Optional `P0`..`P3`, default `P2`. |
| `after` | Optional list `[{"req": "R-<project>-<n>"}]`, at most 8, same project, each already submitted (not draft, not dropped), no cycles. The requirement starts after they merge. |
| `spec.title` | Non-empty, at most 80 characters. |
| `spec.goal` | Non-empty, at most 500 characters. |
| `spec.current` | List of `{"module": "<path>"}` for the modules the change touches. May be empty for a new module. |
| `spec.change` | At least 1 line, each saying what changes. |
| `spec.outcome` | 1 to 8 acceptance items. Rules below. |

## Acceptance items

Each item has `id`, `ears`, `verify`, `verify_detail`, and `sandbox_ok`.

- `id` matches `A<n>`: `A1`, `A2`. Not `AC-1`, not `a1`.
- `ears` is one single-line sentence in Chinese in one of the five EARS forms. Start it exactly like this:
  - `系统应当…`
  - `当 <trigger> 时，系统应当…`
  - `在 <state> 期间，系统应当…`
  - `如果 <fault>，那么系统应当…`
  - `在具备 <feature> 的情况下，系统应当…`
  Use the full-width comma. Any other wording is rejected.
- `verify` is `command`, `test`, `reading` or `ci`. `verify_detail` is never empty.
- `command`: `verify_detail` is a one-line shell command; foreman runs it in the sandbox and the item fails on a non-zero exit. `sandbox_ok` must be `true`: the command must run offline in the project workspace.
- `test`: `verify_detail` describes the tested behavior; it is not executed. `sandbox_ok` must be `true`.
- `reading`: a reviewer judges it. Use it only for what no command can check. `sandbox_ok` may be omitted.
- `ci`: for checks that need a real external environment (a database, a service endpoint, a build tag or env var the local check does not provide). `verify_detail` is `job[, job][: note]` naming the CI job(s); the item passes only when those jobs succeed on the pull request head. foreman does not run it locally. `sandbox_ok` may be omitted.
- A `command` that needs a build tag (`-tags`), an env var assignment or a service endpoint the project's local check lacks is rejected (E-ACC.local_env): re-express it as `ci`.
- Prefer `command` for anything that runs offline. It is the only kind foreman executes.

### Name tests exactly

When a `command` is `go test ... -run <Name>`, every name in the pattern must be a test that really runs. Foreman fails the item when a named test did not run, even if the exit code is 0.

- In the default flow an author writes the failing tests first, then a coder writes production code and may not edit those tests. The author reads your acceptance, so the names you write are the names that get created.
- Use real Go test names (`TestSummaryCsvRoute`), one per behavior, consistent across items. Alternation `-run 'TestA|TestB'` is fine; every branch must exist.
- Do not name tests that exist only in your head, and do not write `-run` patterns that match nothing yet unless the test is part of this requirement.

## Size s

Use `s` only for a small, single-module change. It needs `single_step`:

- `goal`: non-empty, at most 300 characters.
- `acceptance`: at least 1 id, each present in `spec.outcome`.
- `touches`: at least 1 module.

Sizes `m` and `l` need `single_step: null`.

## Checklist before delivery

Tick every line against the file you wrote.

- [ ] `ready` is true, `open_questions` is empty, `schema_version` is 1
- [ ] `req_id` is unused and starts with the project prefix
- [ ] `title` ≤ 80 characters, `goal` ≤ 500 characters (count them)
- [ ] `kind` is one of the three values, `layers` has 1 or 2 entries, `est_lines` is 1 to 800
- [ ] 1 to 8 acceptance items, ids `A1`, `A2`, …
- [ ] every `ears` starts with one of the five EARS forms, one line
- [ ] no `command` item needs a build tag, env var or service the local check lacks (use `ci` naming the CI job)
- [ ] every `command` and `test` item has `sandbox_ok: true` and a non-empty `verify_detail`
- [ ] every `-run` name is a test this requirement creates
- [ ] size s: `single_step` goal ≤ 300, acceptance ids exist, touches non-empty
- [ ] file is valid JSON, no comments, no extra fields, under 256 KiB

Then run `foreman draft check <file>` on the dot-named file before the `mv` below. It runs the inbox's own validation read-only and prints every problem with its error code and a hint. Exit 0 means the inbox will accept the file's contents; 1 means fix the listed problems and run it again. It names any check it skipped (for example req_id reuse when `FOREMAN_HOME` or its database is not reachable). It also prints `warning:` lines that never change the exit code: for example a requirement that only adds tests for behavior that already shipped cannot go red first, so the author would report spec_conflict; rewrite it around new behavior or do not submit it. Lengths count characters, not bytes. The checklist still covers what no validator can see (for example that every `-run` name is a test the requirement creates).

## Deliver

Write the file under a dot-name first, then rename it. The inbox ignores dot-files, so foreman never reads a half-written draft.

```sh
cat > "$FOREMAN_HOME/inbox/.R-myproj-12.json" <<'JSON'
{ ...the draft... }
JSON
mv "$FOREMAN_HOME/inbox/.R-myproj-12.json" "$FOREMAN_HOME/inbox/R-myproj-12.json"
```

Deliver one requirement per file. Do not use symlinks. Foreman reads the inbox every scheduler tick.

## Follow up

After `mv`, check the outcome until the file leaves the inbox.

1. `ls "$FOREMAN_HOME/inbox/done/"` lists your file: accepted. Go to step 3.
2. `ls "$FOREMAN_HOME/inbox/rejected/"` lists your file: rejected. Read `inbox/rejected/<file>.err.txt`, which lists every reason. Fix the draft, rename-deliver it again (same `req_id`), and repeat until it lands in `done/`. Never leave a rejected draft; the owner also gets a Telegram notice once, and expects a fix.
3. `foreman status` shows the requirement, its state, waiting reasons and what needs the owner. Check it when you resume a session and when the owner asks.

If neither directory holds the file after a few minutes, run `foreman status`: the daemon may be down. Tell the owner.

## Common rejections

| Message in `.err.txt` | Fix |
|---|---|
| `E-SPEC.goal.max_len` | Cut `spec.goal` to 500 characters or fewer. Move detail into `change`. |
| `E-SPEC.title.max_len` | Title at most 80 characters. |
| `E-ACC.ears.rule` | Rewrite `ears` as one of the five forms, in Chinese, full-width comma. |
| `E-ACC.id.format` | Use `A1`, `A2`, … |
| `E-ACC.sandbox_ok.rule` | Set `sandbox_ok: true` on `command` and `test` items; make the command offline. |
| `不可执行` (not executable) | Fill `verify_detail`; mark read-only items `reading`. |
| `层数未声明` / `层数 N > 2` | Declare 1 or 2 layers; split the requirement by layer. |
| `kind ... 不是单一取值` | Use `behavior`, `refactor` or `migration`; split mixed work. |
| `估计行数` | `est_lines` positive and at most 800; otherwise split. |
| `验收项 N > 8` | Split into several requirements, 8 acceptance items each at most. |
| `single_step: required when size is s` | Add `single_step`, or change `size` to `m`. |
| `single_step.acceptance ... is not an id in spec.outcome` | List ids that exist. |
| `req_id: ... already used` / `must start with` | Pick an unused id with the project prefix. |
| `after：... 不存在` / `还没有提交` / `已被放弃` | Point `after` at a submitted, live requirement of the same project. |
| `draft.json: json: unknown field` | Remove the extra field. |

## After acceptance

- An accepted draft runs without you. If the work needs a human, the owner gets a Telegram message with buttons: retry (same as `foreman continue <req>`) and drop. Do not click for the owner. Tell them what the requirement is when you report.
- Change the order later with `foreman req after add|rm <req> <prereq>...` and the priority with `foreman req priority <req> P0..P3`.
- When an acceptance check fails because a named test did not run, the coder gets the missing names in the next round. Make sure names in `verify_detail` match the tests this requirement creates before you submit; fix them in a new requirement when a merged one named wrong tests.
