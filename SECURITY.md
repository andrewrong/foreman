# Security

[中文版 / Chinese version](SECURITY.zh-CN.md)

foreman runs AI-written code and can merge and deploy it without a human. This document says what it protects, what it does not, and what you should do before running it.

## Reporting a vulnerability

Use GitHub private vulnerability reporting on this repository (the "Report a vulnerability" button under the Security tab). Do not open a public issue for a vulnerability. Only `HEAD` of the default development branch is supported, and fixes are best effort. This is a one-owner personal project with no response-time promise.

## Scope and non-goals

- foreman is single-owner and single-machine. It is **not** multi-tenant: it does not isolate one owner from another.
- It has not been independently audited.
- The sandbox limits what a model session can read, write and reach. It is a mitigation, not a proof.

## Trust model

| Trusted | Untrusted |
|---|---|
| The owner and the owner's configuration (`FOREMAN_HOME` config, project files, `secrets_dir`) | Model output (code, commit text, results, notes) |
| The foreman binary and spec at the version you built | Repository contents of managed projects |
| | Dependencies pulled in by managed projects |
| | CI logs and tool output |
| | Web content fetched by sessions |

Everything in the right-hand column is treated as possibly hostile. The design relies on three things: the program, not a model, decides state transitions; sessions run in a sandbox with a minimal environment; and credentials that carry real authority never enter a session.

## What each actor can see and do

This table is derived from `internal/sandbox/policy`, `internal/app/wire.go` and `spec/design/access.yaml`.

| Actor | Writes | Reads | Network | Credentials in its environment |
|---|---|---|---|---|
| foremand (unsandboxed daemon, runs as the owner's user) | everything under `FOREMAN_HOME` | everything under `FOREMAN_HOME`, including `secrets_dir` | model API, GitHub, Telegram | GitHub token, Telegram token and model token (it reads them from `secrets_dir`) |
| Coder session | its run temp dir, its own session repo, short temp dir, cache dirs | session repo, toolchain and system paths from `sandbox.read_paths`; denied: owner home, `sandbox.deny_roots`, `secrets_dir`, db, config, inbox, logs | only hosts the policy allows (model host, package registries for the project language, hosts the project declares) | model token; test credentials the project declares |
| Reviewer session | same mechanism as the coder | same mechanism as the coder | same mechanism as the coder | model token; declared test credentials. Differences between the two roles at the sandbox level are not documented here because I did not verify them |
| L0 and check runs (project test commands) | same mechanism | same mechanism | same mechanism | no model token: L0 runs AI-written code and never gets it |
| Owner window | whatever the owner's safehouse profile for that window allows | likewise | likewise | model token under an alias; see below |

An owner window is a terminal session the owner opens for a requirement. It runs under `safehouse` with its own profile (`internal/ops/window`). It is not covered by the session policy above, and its exact limits come from that profile, which I did not review for this document.

Sessions get an environment built from scratch from an explicit allowlist (`Policy.Env()`); the daemon's own environment is never copied in.

## Credentials

- The GitHub token and the Telegram token are held only by foremand, read from `secrets_dir`. `secrets_dir` (and any project `dsn_from` directory) is read-denied and write-denied inside the sandbox.
- **Deliberate exceptions:** the model token (a foreman-specific, revocable token) and test credentials the project explicitly declares are put into the session environment, because a session cannot work without them. Anything a session can read it can also send to any host the sandbox lets it reach, so use a model token that you can revoke and that has a spending limit, and declare only test credentials that carry no production authority.
- foremand refuses to start if the GitHub or model token cannot be read. If the Telegram token is missing, notifications are simply off.

## Sandbox

Sessions run under `srt` (`@anthropic-ai/sandbox-runtime`, seatbelt on macOS). The configuration is generated per run: allowed domains, local binding off by default, and file system allow and deny lists.

- foremand refuses to start with config that lacks `sandbox.srt_path` or `sandbox.deny_roots`, and launching a session fails if the `srt` binary cannot be resolved. An empty `srt_path` is a pass-through that exists only for scripted test sessions; the claude adapter refuses it.
- foreman carries three local patches to `srt`, as scripts in `tools/`. Each copies srt's `node_modules` tree and patches one file; each fails if the expected code is not found, and all were written against srt 0.78.
  - `srt-sysv-patch.sh` adds seatbelt rules for System V shared memory and semaphores, which embedded Postgres needs. srt has no setting for that. It is used only for projects that set `access.sysv_ipc`.
  - `srt-depdirs-patch.sh` lets dependency installs write directory names srt always denies (for example `.vscode` or `.idea`) beneath `node_modules`. `.git/hooks` and `.git/config` stay denied.
  - `srt-browser-patch.sh` denies starting the browsers in `/Applications` (Chrome, Chromium, Edge, Brave) inside a session.
  If you do not run projects that need the first two, you do not need the patches.

## Autonomy: what happens without a human

For a requirement the owner submitted, the pipeline goes through these gates with no human step: the coder session, an authoritative re-run of the project checks (L0), a reviewer session, CI, then the merge. For services configured with `deploy = auto`, the keeper deploys after the merge, checks health, and rolls back if the service does not settle. A change whose diff touches a path in `spec/guardrails.yaml` (for foreman itself, for example the constitution) waits for the owner's approval before merging. Changes touching `deploy_hold_paths` are not auto-deployed; the keeper asks the owner instead.

Limits that stop a runaway: a cost cap per requirement, a turn ceiling per session, a limited number of repair rounds, capped retries with backoff, and hold states that wait for the owner. See the lifecycle in [docs/architecture.md](docs/architecture.md).

To stop things: `foreman cancel <requirement>` drops one requirement; stopping the keeper and foremand processes stops everything. Revoking the GitHub token stops all GitHub access.

## Production data access

`foreman prod` lets an owner window run queries against a project's declared databases. Pipeline sessions (coder, reviewer, intake) have no `foreman prod` and no live data (D-648). Enforcement is in `internal/prod/sqlx`:

- A read-only database accepts exactly one statement that is a `SELECT` or `WITH`. Postgres additionally runs inside `BEGIN READ ONLY` with a statement timeout; SQLite is opened with `mode=ro` and `query_only`. Row count and time are capped.
- This is **not** a database-level read-only role. A statement that slips past the parser would still run with the credentials in the DSN. Give the DSN a role that can only read, and do not rely on the parser.
- Query results go into the window's model context, and from there they can appear in summaries, notes and Telegram messages. Treat anything you let a window query as data that can leave the machine. Do not expose personal data this way.
- A database declared `access = rw` skips these read-only checks.

## Prompt injection

Prompt injection is an acknowledged residual risk. A session has private data (the source, the model token), reads untrusted input (repository files, dependencies, web pages, CI output) and can talk to outbound hosts. foreman cannot remove that combination. Current mitigations: the host allowlist; the credentials that matter most (GitHub, Telegram) are absent; the program, not the model, controls merges and state; a separate reviewer session and CI before merge; and cost and turn caps. A determined injection can still make a session send out what it can read.

## Telegram

Telegram bot messages are not end-to-end encrypted. Anything foreman sends or receives passes through Telegram's servers. Use a dedicated bot and keep sensitive content out of what it reports.

## Intake is owner-only

- Intake accepts messages from one configured `chat_id` only; messages from any other chat are ignored. Without a `chat_id`, intake and notifications are off.
- The inbox directory is not writable or readable from the sandbox.
- foreman does not read GitHub issue or comment bodies into prompts. The forge client creates comments but has no code path that reads them. Pull request titles and authors are mirrored into the local database for the console only.
- Message text is not logged, and it is scanned by the privacy guard before use.

## Hardening advice

- Run foreman under a dedicated OS user, ideally on a dedicated machine.
- Use branch protection so the token cannot push to the main branch directly; the pipeline then must go through the PR and CI gates.
- Create a dedicated Telegram bot for foreman.
- Use a fine-grained GitHub token limited to the repositories foreman manages.
- Use a revocable model token with a spending limit.
- Give prod database DSNs a read-only role.
