---
name: foreman-submit
description: Submit a requirement to foreman and follow it up. Use when asked to "submit a requirement to foreman", "send this to foreman", "file a foreman requirement", "投需求", "给 foreman 提需求", or when a foreman inbox draft was rejected.
---

# Submit a requirement to foreman

Foreman builds a requirement end to end from one JSON file, the draft. You write the draft, drop it in the inbox, then watch it until it is merged or handed back. A rejected draft is yours to fix and resubmit.

## Setup

- `$FOREMAN_HOME` must be set. If it is not, ask the owner for it.
- The requirement you file is the unit of work, and you split it yourself. A small change is one ordinary requirement (one behavior change). Work in 2 to 4 dependent parts is one [bundle](#one-big-requirement-in-several-parts-bundle). Use separate requirements with `after` only when the pieces are independent, or one must be live before the next can be done.
- Copy [example-draft.json](example-draft.json) (size m) or [example-single-step.json](example-single-step.json) (size s) and edit it. [example-with-inputs.json](example-with-inputs.json) shows a draft that carries real samples of external input. All three pass the validator as shipped.

## Draft fields

`draft.json` is strict: unknown fields and trailing text are rejected. Every field below is required unless marked optional.

| Field | Rule |
|---|---|
| `schema_version` | `1` |
| `req_id` | `R-<project>-<n>`, `<project>` is a project foreman manages, `<n>` unused. Take the next number after the highest in `foreman status`, `inbox/done/` and `inbox/rejected/`. A rejected draft never stored its id, so reuse that id when resubmitting. `draft submit` refuses an id that is pending or used; then take the next number. |
| `ready` | `true` |
| `open_questions` | `[]`. Ask the owner first; submit only when nothing is open. |
| `size` | `s`, `m` or `l`. `s` = one small change; the rest are built as one session. |
| `single_step` | Object when `size` is `s`, otherwise `null`. See Size s. |
| `kind` | One of `behavior`, `refactor`, `migration`. One value per requirement; in a bundle each part has its own and parts may differ. Never mix kinds within one requirement or part. |
| `layers` | 1 or 2 distinct names of layers touched (data model, compute, API, page). 3 or more: split by layer (see Bundle). |
| `est_lines` | Positive integer, estimated non-test lines. Over 800 is rejected; 400 to 800 is accepted and recorded as large. |
| `priority` | Optional `P0`..`P3`, default `P2`. |
| `after` | Optional list `[{"req": "R-<project>-<n>"}]`, at most 8, same project, each already submitted (not draft, not dropped), no cycles. The requirement starts after they merge. When several requirements touch the same module, order them with `after`. |
| `spec.title` | Non-empty, at most 80 characters. |
| `spec.goal` | Non-empty, at most 500 characters. |
| `spec.current` | List of `{"module": "<path>"}` for the modules the change touches. May be empty for a new module. |
| `spec.change` | At least 1 line, each saying what changes. |
| `spec.outcome` | 1 to 8 acceptance items. Rules below. |
| `design` | Required for a frontend change. Design source and screenshots. See "前端需求要附设计稿". |
| `inputs` | Optional. Faked samples, in the real format, of the external data the change consumes. See "外部输入要附真实样本". |
| `assumptions` | Optional list of strings: what you did not verify. |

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

### Write selectors that name the tests

foreman gives the coder, for each `command` item, a line `selects tests: <names>` read mechanically from the command: `go test -run` names, `pytest -k` terms or explicit `file::test` ids. The coder names its tests to match. A selector that matches nothing fails the item (`no test matches -run <Name>` or `pytest exit 5`), even with exit code 0, and costs a repair round.

- Write the verify command so the selector names the tests the requirement will create: `go test ./internal/api/... -run 'TestSummaryMissingMonth404'`, `pytest tests/test_summary.py -k missing_month`. One real-looking name per behavior; alternation `-run 'TestA|TestB'` is fine, every branch must be created.
- Commands foreman cannot read a selector from (`npm test`, `pytest` without `-k`) work but give the coder no names. Prefer a selector.
- The coder writes the tests itself, test-first, and may edit them. Do not name tests that exist only in your head, and do not use a pattern that selects nothing unless this requirement creates the test.
- The coder writes the tests first, and the reviewer judges whether they assert the acceptance items. Describe new behavior, not only that code should have tests.

## 外部输入要附真实样本

The coder runs in a sandbox with no network, credentials or live data. If the change parses a tool's output, an API response, a file or log format, or a database row, and you give no sample, the coder invents one: its tests pass on the invention and production breaks.

Applies only when the change consumes external data. A requirement without external input skips this section; leave `inputs` out.

When it applies:

1. Only faked samples may enter a requirement: real values must never reach the draft, because the coder copies samples into the repository. Pipe the output of the command or query straight into `foreman draft fake`, without reading or saving the real one, for example:

   ```sh
   foreman prod <project> sql "select row_to_json(t) from (...) t" | tail -n +2 | foreman draft fake --jsonl --keep status -
   ```

   It reads a file or `-` (stdin) holding one JSON document, or with `--jsonl` one JSON value per line, and writes the fake to stdout. The fields named by `--keep` (repeat it) stay as they are: only a value of a fixed set, a plain word of at most 24 ASCII letters and `_`, such as a status or a currency. When it refuses, it writes nothing and names the field paths. The judge proves only how values are written, not where they are from: a real amount of up to three significant digits or a one-word real name in a kept field would pass. So always make the sample with the command; never type one from real values or try real data to see whether it passes, and never keep a field that holds names of people, accounts or places.

   Text that is not JSON (logs, command output) goes through `--text`: `<command> | foreman draft fake --text -`. It replaces what it can recognise by its shape (dates, IPs, email addresses, URLs, domains, phone numbers, UUIDs, hex strings, numbers of more than three significant digits). A text that holds JSON, whole or broken, is refused: give the JSON as its own sample. Database output is always rows of JSON (`row_to_json`), never text.
   **Faked is not public.** No command recognises the names of people, companies or projects, or any other word, and a number of at most three digits stays. Put such words in the terms lists and read every sample before delivering it.

   Take the shape that matters, including the edge cases: an absent field, a disabled entry, remaining versus used. For database rows select one JSON object per row; plain table output is refused.
2. Add one `inputs` entry per source: `name`, `kind` (`cli`, `http`, `file`, `db`, `log`, `other`), `source` (the exact command or URL), `sample` (the output of `foreman draft fake`, at most 32 KiB each and 128 KiB in all; cut the input to a representative excerpt), `captured_at` (UTC time), and `keep` (the JSON field names left unfaked: the same ones you passed to `--keep`, only enum-like values such as `status`).
3. If you could not capture it (no login, no access), set `sample_unavailable` to the reason instead of `sample`. Never invent a sample of a format you did not capture.
4. Faking does not preserve invariants between numbers (sums, order, signs): write each one the change relies on into the requirement as a rule. `draft check`, `draft submit` and the daemon judge every sample (`E-SPEC.input.fake`); do not hand-edit a refused sample until it passes, generate it again. Every other text of the draft, design files and screenshots of pages keep the format but use invented values (accounts, names, amounts, holdings, quantities, contacts, IPs, IDs), never derived by adjusting a real one; render screenshots with fake data. The same three checks refuse the paths, emails, addresses, tokens and private words the push gate knows (`E-SPEC.input.private`); they cannot know an amount or a holding, so that part is yours. Use addresses from 192.0.2.0/24, domains `example.com` or `*.test`, and `~/...` for a home directory in `source`.
5. List in `assumptions` what you did not verify, for example "field X is always present". The coder and reviewer see it; it is not enforced.

foreman writes each sample to a file in the coder's workspace, named `*.fake.*` when it passes the judge. The coder's tests must use those, and the reviewer checks that they do. `draft check` warns when the draft text says it parses an external tool, API or format and `inputs` is empty.

## 前端需求要附设计稿

A requirement that adds or changes a page or UI must attach its design; a page described only in words is not accepted by the owner's rule. [example-with-design.json](example-with-design.json) shows the shape.

1. Put the design source (`.html`, `.css`, `.svg`) and the screenshots (`.png`, `.jpg`, `.jpeg`) next to the draft file.
2. Add one `design` entry per file: `path` (relative to the draft file, no `..`) and `note` (what the file shows, for example the page and its viewport size). File names must be unique.
3. Limits: 12 files, 2 MiB each, 8 MiB in all. `draft check` reports a missing or oversized file.

`draft submit` stores copies of the files. The coder and the reviewer get them in their run directory, render the page with the configured headless browser and compare screenshots. When no browser is configured the prompt says so and they must not claim a visual match.

## Size s

Use `s` only for a small, single-module change. It needs `single_step`:

- `goal`: non-empty, at most 300 characters.
- `acceptance`: at least 1 id, each present in `spec.outcome`.
- `touches`: at least 1 module.

Sizes `m` and `l` need `single_step: null`.

## One big requirement in several parts (bundle)

For one piece of work that comes in dependent parts, or is too big for one requirement (more than 800 lines, 8 acceptance items or 2 layers), submit a bundle: one file, one `req_id`, several `parts`. foreman builds the parts in order on one branch (part 2 continues from part 1's commits), checks and reviews each part on its own, runs CI on the whole branch after the last part and merges once. [example-bundle.json](example-bundle.json) shows the shape and passes the validator.

- The outer level has only `schema_version`, `req_id`, `ready`, `open_questions`, `priority`, `after` and `parts`. It has no `spec`, `kind`, `layers` or `est_lines`.
- Each part is an ordinary draft body: `spec`, `size`, `single_step`, `kind`, `layers`, `est_lines`, optional `inputs`, `assumptions`, `design`. A part has no `req_id`, `after`, `priority` and no nested `parts`.
- Every part obeys the single-requirement limits on its own (at most 800 lines, 8 acceptance items, 2 layers). Acceptance ids `A1`.. are numbered inside each part.
- Aim for 2 to 4 parts; `draft check` warns above 4. The hard limit is 20 parts. Order them so each part builds on the earlier ones; nothing is merged or deployed before the last part is done.
- `kind` is per part and parts may differ. A new table or data migration is a part of its own.
- `foreman draft check` and the inbox use the same check; every message starts with `部分 k：` (part k). Design files of all parts are attached together, so two parts may not use different files with the same base name.

When foreman hands a part back to you (a part's coder reported a spec conflict or an unclear requirement, and the note names the part), or a part is handed off because its review used up its repair rounds: revise that part and the ones after it, then submit a bundle file with the SAME `req_id` that holds only those remaining parts, in order. foreman replaces the parts from the blocked one onward, keeps the finished parts and their commits, and continues on the same branch with fresh repair rounds; the open question to the owner is closed. Any other state or hand-off refuses the id, and the rejection says why. Together the finished and the resubmitted parts may not exceed 20. If a part cannot be done at all, say so in the hand-back answer so the owner can decide; if the owner drops the requirement the whole bundle stops and nothing is merged.

Bundle or separate requirements: when the pieces come from one piece of work, depend on each other in order, and none needs to go live before the last one is done, use a bundle. Use separate requirements with `after` when the pieces are independent, or when one must be live before the next can be done (for example it changes live behaviour you need to see working first). You decide by this rule; do not ask the owner which form to use. When you confirm the requirement's content with the owner (still required), say in one Chinese sentence how many parts it has and that nothing goes live until all parts are done.

If you do chain a requirement after one that has not started coding yet, add an `assumptions` entry that starts with `独立提交：` and gives the reason, for example `独立提交：前一个要先上线才能验证这个`.

## Checklist before delivery

Tick every line against the file you wrote.

- [ ] `ready` is true, `open_questions` is empty, `schema_version` is 1
- [ ] `req_id` is unused and starts with the project prefix
- [ ] `title` ≤ 80 characters, `goal` ≤ 500 characters (count them)
- [ ] 2 to 4 dependent parts are one bundle, not an `after` chain; a chain kept on purpose says why in `assumptions` (`独立提交：…`)
- [ ] bundle: 4 parts or fewer, each part with its own single `kind`, a new table or data migration in its own part; the owner was told the part count and that nothing goes live until all are done
- [ ] `kind` is one of the three values, `layers` has 1 or 2 entries, `est_lines` is 1 to 800
- [ ] 1 to 8 acceptance items, ids `A1`, `A2`, …
- [ ] every `ears` starts with one of the five EARS forms, one line
- [ ] no `command` item needs a build tag, env var or service the local check lacks (use `ci` naming the CI job)
- [ ] every `command` and `test` item has `sandbox_ok: true` and a non-empty `verify_detail`
- [ ] every `-run` / `-k` selector names a test this requirement creates
- [ ] size s: `single_step` goal ≤ 300, acceptance ids exist, touches non-empty
- [ ] if the change adds a new input (a Config field, a reader) to a page or compute package: `current` includes the production wiring module, `change` names the wiring file, and one outcome item tests the wiring
- [ ] a frontend change attaches its design source and screenshots in `design`
- [ ] the change consumes external data: `inputs` hold samples made by `foreman draft fake` (or `sample_unavailable` with the reason) and `assumptions` name what is unverified; otherwise no `inputs`
- [ ] file is valid JSON, no comments, no extra fields, under 256 KiB

Then run `foreman draft check <file>` before delivering. It runs the inbox's own validation read-only and prints every problem with its error code and a hint. Exit 0 means the inbox will accept the file's contents; 1 means fix the listed problems and run it again. It names any check it skipped (for example req_id reuse when `FOREMAN_HOME` or its database is not reachable). It also prints `warning:` lines that never change the exit code: for example a requirement that only adds tests for behavior that already shipped cannot go red first, so the coder cannot show red first; rewrite it around new behavior or do not submit it. Another: when the project configures wiring and input module prefixes, a `current` that lists an input (page or compute) module but no production wiring module warns that the new input changes nothing in production until wired; add the wiring module to `current`, name the wiring file in `change`, and add an outcome item that tests the wiring. Another: the draft text says it parses an external tool, API or format but `inputs` is empty; capture a real sample. Two are about splitting: a plain draft whose `after` names a requirement that has not started coding (or is still pending) could be one bundle with it, unless an `assumptions` entry `独立提交：<reason>` says why not; and a bundle of more than 4 parts should use fewer. A third: the draft's modules overlap those of an unfinished requirement of the project (submitted and not merged, or still pending in the inbox) that `after` does not name; add it to `after` so the two are built in order (a pending one only once it is accepted). Every `command` item is also run, as the pipeline would, on a clean checkout of the project's base branch (tools from the repo's `mise.toml` through `mise exec`): it prints `acceptance <id>: passes on the base branch`, or `fails on the base branch` with the last 10 lines of output. A base failure is expected when the change is not made yet and does not reject the draft; but if it is unrelated to the change (a compile error on a clean checkout, a missing generated file), the command lacks a setup step (generating a file, running a script): put it in the command. Never put a dependency install (`pnpm install`, `npm ci`, `yarn add`) there: foreman installs the dependencies itself, and in the checking stage `node_modules` is a shared read-only tree, so an install in a command fails there (ERR_PNPM_EPERM) although it passes here in a clean clone. A `command` item that runs one draws a `warning:` naming the item; delete the install part. `acceptance: could not run: <why>` means the tool environment could not be built (`mise.toml` present but no `mise`, no clone, a command that cannot be started) and fails the check; a base branch without `mise.toml` is not an error: the commands run on the plain PATH and one line says so; without `FOREMAN_HOME` or a matching project the items are reported skipped. Lengths count characters, not bytes. The checklist still covers what no validator can see (for example that every selector names a test the requirement creates).

## Deliver

Write the draft to a file outside the inbox, then hand it to `foreman draft submit`.

```sh
cat > "$TMPDIR/R-myproj-12.json" <<'JSON'
{ ...the draft... }
JSON
foreman draft submit "$TMPDIR/R-myproj-12.json"
```

It runs the same validation as `draft check`, then delivers the file as `$FOREMAN_HOME/inbox/<req_id>.json` in one step: foreman never reads a half-written draft and no pending file is ever replaced. A non-zero exit means nothing was delivered: fix the printed problems, or take another number if the `req_id` is already pending or used. Do not write, copy or `mv` files into the inbox yourself: that can overwrite another window's requirement.

One file holds one requirement: an ordinary draft or a bundle. Foreman reads the inbox every scheduler tick.

## Follow up

After `draft submit`, check the outcome until the file leaves the inbox.

1. `ls "$FOREMAN_HOME/inbox/done/"` lists your file: accepted. Go to step 3.
2. `ls "$FOREMAN_HOME/inbox/rejected/"` lists your file: rejected. Read `inbox/rejected/<file>.err.txt`, which lists every reason. Fix the draft, `draft submit` it again (same `req_id`), and repeat until it lands in `done/`. Never leave a rejected draft. The owner is not messaged about rejections (Telegram carries only owner decisions); the reasons are in the `.err.txt` and in `foreman status`.
3. `foreman status` shows each requirement, its state, waiting reasons and recent rejections. Check it when you resume a session and when the owner asks.

If neither directory holds the file after a few minutes, run `foreman status`: the daemon may be down. Tell the owner.

## Common rejections

| Message in `.err.txt` | Fix |
|---|---|
| `E-SPEC.goal.max_len` | Cut `spec.goal` to 500 characters or fewer. Move detail into `change`. |
| `E-SPEC.title.max_len` | Title at most 80 characters. |
| `E-ACC.ears.rule` | Rewrite `ears` as one of the five forms, in Chinese, full-width comma. |
| `E-ACC.id.format` | Use `A1`, `A2`, … |
| `E-ACC.sandbox_ok.rule` | Set `sandbox_ok: true` on `command` and `test` items; make the command offline. |
| `E-ACC.cmd_missing` | A `command` item starts a program the project's check environment cannot resolve (`command -v` fails, so the item exits 127). Run it through the project's runner, e.g. `uv run pytest ...` instead of `pytest ...`. `foreman draft check` does not resolve programs by name; it runs the commands themselves (see "Acceptance on the base branch" in the check output) and only the inbox rejects with this code. |
| `E-ACC.cmd_parse` | A `command` item is not valid shell (unbalanced quote, bracket or operator); the message carries the parser's reason. Fix the line so `sh -c` can run it. |
| `E-ACC.remote_ref` | A `command` item passes an `origin/<x>` revision (`origin/main`, `origin/HEAD`, `origin/main...HEAD`) to git. Session clones have no `origin/*` remote-tracking refs, so git exits 128 (bad revision) and the item can never pass. Use the local branch name: `git diff --quiet main -- compose.yaml Dockerfile`. |
| `E-SPEC.input.sample` | An `inputs` entry has neither `sample` nor `sample_unavailable`. Add the faked sample, or give the reason there is none. |
| `E-SPEC.input.fake` | A sample is not proven fake. Generate it with `foreman draft fake` (database rows as one JSON object per row); do not hand-edit it until it passes. A field that must stay as it is goes into `keep` (plain words only; every name must be a field of the sample). Text is faked with `--text` and may not hold JSON. A sample that passes is not thereby public: names are not recognised. |
| `E-SPEC.input.size` | A sample is over 32 KiB, or all samples over 128 KiB. Cut to a representative excerpt. |
| `不可执行` (not executable) | Fill `verify_detail`; mark read-only items `reading`. |
| `层数未声明` / `层数 N > 2` | Declare 1 or 2 layers; split by layer (see Bundle; inside a bundle, into more parts). |
| `kind ... 不是单一取值` | Use `behavior`, `refactor` or `migration`; split mixed work into bundle parts or separate requirements. |
| `估计行数` | `est_lines` positive and at most 800; otherwise split (see Bundle; inside a bundle, into more parts). |
| `验收项 N > 8` | Split (see Bundle; inside a bundle, into more parts), 8 acceptance items each at most. |
| `single_step: required when size is s` | Add `single_step`, or change `size` to `m`. |
| `single_step.acceptance ... is not an id in spec.outcome` | List ids that exist. |
| `req_id: ... already used` / `must start with` | Pick an unused id with the project prefix. |
| `after：... 不存在` / `还没有提交` / `已被放弃` | Point `after` at a submitted, live requirement of the same project. |
| `draft.json: json: unknown field` | Remove the extra field. |

## After acceptance

An accepted draft runs without you: a fresh coder session writes the tests and code (L0 first), check, review, CI, merge. Every repair round is a new coder session with a mechanical hand-off note.

Telegram carries only decisions that belong to the owner (a second cost cap raise, guardrail approvals, permission requests). Technical hand-offs are silent: you see them in `foreman status` (section "等待开发会话") and handle them through the CLI.

| Command | Use |
|---|---|
| `foreman status` | requirements, states, waiting reasons, recent rejections |
| `foreman asks` | open asks: Q-id, requirement, question, option ids |
| `foreman answer <Q-id> <option-id>` | answer an ask as a Telegram tap would; option ids are the ones `asks` lists (`retry`, `drop`, `raise`, `resume`, `grant`, `deny`) |
| `foreman continue <req>` (same as `resume`) | take a handed-off requirement back after you fixed the cause |
| `foreman cancel <req>` | stop a requirement |
| `foreman req after add\|rm <req> <prereq>...` | change the order |
| `foreman req priority <req> P0..P3` | change the priority |

Retry or continue a hand-off only when the cause is understood; do not loop. Do not answer owner decisions (cost raises past the first, `grant`/`deny` approvals) for the owner: tell them what the ask is.

Done means the managed project's live service runs a version that contains the merge. A merged pull request is not done: check the project's deploy line in `foreman status` ("最近部署"), and report done only when the live version includes it.

If a merged requirement named wrong test selectors, fix them in a new requirement.
