# Architecture

[中文版 / Chinese version](architecture.zh-CN.md)

This page is a 30-minute tour of how foreman is built. It is written for an engineer who has never seen the repository. Every claim here comes from the code or the spec at the time of writing; where I could not confirm something, it says so. The spec (`spec/`) is the authority; if this page and the spec disagree, the spec wins.

## 1. System context

```mermaid
flowchart TB
  owner[Owner]
  tg[Telegram]
  web[Web console]
  win[Owner windows]
  fd[foremand daemon]
  keeper[keeper]
  sess[Sandboxed sessions]
  gh[GitHub]
  model[Model API]
  svc[Managed project services]
  owner --> tg
  owner --> web
  owner --> win
  tg <--> fd
  web --> fd
  win --> fd
  fd --> sess
  sess --> model
  fd <--> gh
  keeper --> fd
  keeper --> svc
  gh --> keeper
```

- **foremand** is the one resident daemon (`foreman daemon`). It owns the databases, the scheduler, the GitHub and Telegram credentials and the session launcher.
- Other `foreman` subcommands (`status`, `cancel`, `answer`, `ship`, ...) talk to it over a Unix socket. A loopback TCP listener serves only `/health` and `/lifecycle/*`.
- **Web console** (`foreman web`) is a separate process. It listens on loopback only, accepts only loopback origins, checks same-origin on POST and proxies a whitelist of GET endpoints to the daemon API (D-490).
- **keeper** (`foreman keeper`) supervises foremand and the services of managed projects, deploys merged changes and rolls back failed ones.
- **Sessions** are model runs (coder, reviewer, intake) in a sandbox. They never talk to GitHub or Telegram; foremand does that for them.

## 2. Process model

One binary, `foreman`. The `foreman daemon` subcommand starts foremand, which reads `FOREMAN_HOME`. Inside it, a scheduler ticks over active requirements. Each tick looks at every requirement's state, decides what is next, and starts at most as many sessions as the resource gate allows (`parallel.workers`, cost and rate limits).

State lives in SQLite (`modernc.org/sqlite`, no cgo): `global.db` (requirements, runs, asks, config revisions), `work.db` and `ci.db`. A single writer opens each database; migrations are versioned.

The key discipline is **C-01: only `Transition` writes state**. The state function is pure: given the current state and an event, it returns the next state and a list of effects. The transition's transaction touches the database only (TX-1). A reconciler then performs external actions (spawn a session, call GitHub, send a message) idempotently and feeds the outcome back as a new event. Because of that, a crash at any point leaves a state the daemon can resume from.

When the main loop stalls, loopback `/health` returns 503 and the daemon first saves all goroutine stacks to a file, so that the keeper's restart does not erase the evidence (D-587).

## 3. Module layering

foreman is organised into modules and layers. The rules live in `spec/design/modules.yaml` and are enforced by tests in `internal/repocheck` (module imports, package sizes, no global mutable state).

```mermaid
flowchart TB
  subgraph L5[Layer 5]
    cli["cli: cmd/foreman and internal/app"]
    webm[web]
  end
  subgraph L4[Layer 4]
    keeperm[keeper]
    opsm["ops: ship, window, hook"]
    apim[api]
    reportm[report]
  end
  subgraph L3[Layer 3]
    pipeline["pipeline: state, sched, blueprint"]
    stage["stage: code, check, review, merge"]
    role["role: intake"]
    prod[prod]
  end
  subgraph L2[Layer 2]
    forge[forge]
    harness[harness]
    sandbox[sandbox]
    workspace[workspace]
    notify[notify]
    resource[resource]
  end
  subgraph L1[Layer 1]
    store[store]
    config[config]
    secrets[secrets]
  end
  subgraph L0[Layer 0]
    base["clock, spec, prompts, privguard, procid, shorttmp"]
  end
  L5 --> L4
  L4 --> L3
  L3 --> L2
  L2 --> L1
  L1 --> L0
```

The rules that matter most:

- A module may import only the modules listed in its `uses` entry; a lower layer never imports a higher one (D-078).
- **Only the `cli` module composes concrete implementations** (`internal/app` is the composition root). Everything else depends on small interfaces it defines itself. `pipeline` does not import `stage` or `role`; `stage`, `role` and `prod` return event values that the scheduler hands to `Transition`.
- GitHub is reached only through `internal/forge` (the only importer of the GitHub client libraries), and models only through `internal/harness` (C-10).
- Only `internal/secrets` opens files under the secrets directory (MD-5).
- Size limits (C-03): a package has at most 3000 non-test and 4500 test lines, and a file at most 600 lines. Named exceptions are in `modules.yaml` (for example `internal/app`, `internal/sandbox/launch`, `internal/pipeline/sched`, `internal/stage/check`).

## 4. Requirement lifecycle

A requirement is a unit of work the owner asked for. Its blueprint flow (`spec/design/state-machine.yaml`) has these main states; failure paths are summarised, not all drawn.

```mermaid
stateDiagram-v2
  [*] --> drafted
  drafted --> queued: draft valid
  drafted --> rejected: draft invalid
  queued --> coding: dispatched
  queued --> waiting: deps or quota
  queued --> hold_cost: cost cap
  coding --> checking: coder ok
  checking --> reviewing: checks pass
  checking --> queued: checks fail, repair
  reviewing --> ci_wait: approved
  reviewing --> queued: changes requested
  ci_wait --> merging: CI pass
  ci_wait --> queued: CI fail, repair
  merging --> done: merged
  coding --> handed_off: caps exhausted
  checking --> handed_off: caps exhausted
  handed_off --> queued: owner continues
  queued --> dropped: owner drops
  done --> [*]
  dropped --> [*]
  rejected --> [*]
```

Notes:

- Dispatch is guarded in the order cost, dependencies, lease. There are further hold states (`hold_turns`, `hold_review`, `hold_env`, `hold_guardrail`) that wait for the owner.
- After the coder reports ok, **the program re-runs the L0 checks itself**; the coder's claim is not trusted.
- A failed check or CI run sends the requirement back to `queued` for a repair round; there are at most 2 repair rounds, and the second round is a new session. Repeated failures end in `handed_off`, which the owner can continue.
- Caps (initial values, from the state-machine spec): cost cap 5 USD (the first overrun is auto-raised, D-299), coder turn ceiling 100, infra retries 4 with backoff 1, 5, 15 and 30 minutes, CI extensions 12.
- **Deploy and verify are not in this state machine.** After `done`, the keeper deploys and a separate per-requirement "live" record tracks whether the running service contains the merge (D-331). Merged is not the same as live.

## 5. One requirement, end to end

```mermaid
sequenceDiagram
  participant O as Owner
  participant D as foremand
  participant S as Session in sandbox
  participant G as GitHub
  participant K as keeper
  O->>D: describe need via Telegram
  D->>S: intake session
  S-->>D: draft
  O->>D: confirm draft
  D->>D: validate draft, queue
  D->>D: L0 prepare in sandbox
  D->>S: coder session
  S-->>D: result and commits
  D->>D: re-run checks
  D->>S: reviewer session
  S-->>D: approve or changes
  D->>G: push branch, open PR
  G-->>D: CI result
  D->>G: merge
  K->>K: build and deploy
  K->>K: health check
  K-->>O: notify live or rolled back
```

1. **Intake.** The owner writes `/new` in Telegram. An intake session turns the conversation into a draft that is stored in the database. The owner confirms with a button.
2. **Plan.** The draft is validated against the intake protocol (acceptance items, estimated size) and the requirement is queued.
3. **L0 prepare.** Before the coder starts, the project's toolchain and dependencies are prepared inside the sandbox. This is where environment trouble in managed projects tends to show up.
4. **Coder.** A coder session works in its own session repo (a shared clone of the daemon's mirror). It gets a script that runs the project's L0 checks so it can self-check (D-221).
5. **Checks.** foremand re-runs L0 on the coder's branch. This is the authoritative gate.
6. **Reviewer.** A separate reviewer session reads the change and either approves or asks for changes.
7. **CI and merge.** foremand pushes the branch, opens a PR through `internal/forge`, waits for CI and merges. If the base moved, it goes back to waiting for CI.
8. **Deploy and verify.** The keeper builds services declared `deploy = auto`, switches `current` atomically, checks health and rolls back if the service does not settle. The owner is told the result.

## 6. Roles and the harness

Models are used through `internal/harness`, which has an adapter interface (`api`), a `claude` adapter that drives the `claude` CLI, an `agy` adapter, and a `scripted` adapter that tests use. Role prompts are in `prompts/<role>.md` and language profiles in `profiles/` (both embedded in the binary). The `role` module holds intake; improver is planned for v2. Coder, reviewer and merge are stages in `internal/stage`.

Each run gets a `context.md` assembled by the program, and returns a structured result that the program validates (`spec/design/protocol-run.yaml`). Bad results count against a cap and are retried.

## 7. Workspace and worktrees

foremand keeps its own mirror of each managed repository (`repo.git`). Sessions work in their own clone of the mirror (`clone --shared`, D-045), so a session can change only its own repo; the mirror and the integration worktree are write-denied in the sandbox. Integration (merge to the target branch) happens in foremand's own worktree.

## 8. Sandbox and trust boundary

```mermaid
flowchart LR
  subgraph trusted["Trusted: runs as owner user"]
    fd[foremand]
    sec[secrets dir]
    db[databases and config]
    mirror[repo mirror]
  end
  subgraph box[srt sandbox]
    sess[Session]
    repo[Own session repo]
    tmp[Run temp dir]
  end
  net[Allowed hosts only]
  fd -->|launch with minimal env| sess
  sess --> repo
  sess --> tmp
  sess --> net
  sess -.denied.-> sec
  sess -.denied.-> db
  sess -.denied.-> mirror
```

The sandbox is `srt` with seatbelt on macOS. The policy (`internal/sandbox/policy`) generates the settings per run: allowed domains, writable paths (run temp, own session repo, short temp, caches) and denied reads (owner home, secrets, databases, config, inbox, logs). The session environment is built from an allowlist; the only credentials in it are the model token and declared test credentials. See [SECURITY.md](../SECURITY.md) for the full picture and its limits.

## 9. Checks and gates

- **L0** is a per-project, per-language set of commands (lint, build, tests; defined by the profile in `profiles/` and the project config). It runs in the sandbox without the model token.
- **Review** is a model session; **CI** runs on GitHub; **merge** goes through the forge.
- **Guardrails** (`spec/guardrails.yaml`, D-039) hold a requirement for owner approval before merge when its real diff touches a listed path, such as the constitution or the guardrail list itself (`hold_guardrail`).
- Repository-level checks (`internal/repocheck`) enforce package sizes, module dependencies, no real clock in tests (C-05), no `gh` execution and more, as ordinary Go tests.
- Spec lint (`internal/spec/lint`) and the state-table check (`smcheck`) keep the spec and tests consistent; `tools/testtrace.rb` keeps `spec/tests.yaml` (the trace from spec entries to test names) current.

## 10. Notifications and asks

`internal/notify` sends and receives Telegram messages (messages to the owner are in Chinese). **Asks** are structured questions to the owner with buttons (for example "raise the cost cap?"); the answer becomes an event. Intake accepts messages only from one configured chat id. A `foreman note` command and the `note` package let sessions and the owner leave short notes that can be pushed to Telegram.

## 11. Production access

`foreman prod <project> ...` runs inside foremand (D-335). Only owner windows can call it; pipeline sessions have no prod access (D-648). It can list services, tail logs, run SQL, make HTTP requests and take screenshots, with an audit trail. SQL on a database declared read-only must be one `SELECT` or `WITH` statement run in a read-only transaction (Postgres) or a read-only, `query_only` connection (SQLite). It is not a database role; see SECURITY.md.

## 12. Deploy, ship and self-hosting

foreman develops foreman. The same pipeline runs on this repository; the keeper deploys the result.

```mermaid
flowchart LR
  work[Worker branches] --> check["ship --check: red check, merge, fast gate, slow gate"]
  check --> ship[foreman ship]
  ship --> cibranch[push ci branch]
  cibranch --> ci[GitHub CI]
  ci -->|green| dev[push dev branch]
  dev --> keeper[keeper sees new head]
  keeper --> build[build into releases dir]
  build --> switch[switch current]
  switch --> settle{settles?}
  settle -->|yes| live[live]
  settle -->|no| rollback[roll back]
  keeper -.binary replaced.-> reexec[keeper re-executes itself]
```

- `foreman ship` merges worker branches into the development branch in a temporary worktree, running red-test, revert, fast and slow gates (size, dead code, advisor review, related tests, real-sandbox tests), then pushes a `ci/*` branch, waits for CI, and only then pushes the development branch (D-329). `foreman ship --check` runs the same code without pushing (D-519).
- The keeper (`spec/design/keeper.yaml`, D-136) deploys foreman itself from the CI-green head of the development branch, and other services when `deploy_hold_paths` allow. It builds into `releases/<sha>/`, switches `current` atomically and keeps a few releases. When it notices its own binary replaced and no deploy is running, it re-executes itself.
- Health checks and error-burst, disk and silence checks only notify the owner; they never restart anything (D-480).

## 13. Spec guide

`spec/` is the single source of truth; code follows it, not the other way round.

- `spec/constitution.yaml`: C-01 to C-14, the hard invariants, injected into every AI session (C-01 only Transition writes state; C-03 size limits; C-04 module dependency direction; C-05 no real clock in tests; C-08 credentials; C-09 privacy; C-10 GitHub only via forge, models only via harness; C-13 config snapshot per run; C-14 prefer existing libraries).
- `spec/design/*.yaml`: design documents per area (modules, state machine, access, config, keeper, protocols, prod access, onboarding, forge, ops, ...).
- **Decisions** are numbered `D-nnn` and are append-only. New entries go at the end of `spec/decisions.yaml`; superseded entries move to `spec/decisions-archive/` and older active ranges are frozen in `spec/decisions/D-001-200.yaml` and `D-201-400.yaml` (D-566, D-576). The three locations form one decision set; an id appears in exactly one file. Each entry names the tests that enforce it (`enforced_by`).
- `spec/tests.yaml` traces spec entries to Go test names; a test named `test:foo-bar` is `TestFooBar`. Spec lint checks that every table row and effect has a test.

### Representative decisions

| Id | Gist (English / Chinese) |
|---|---|
| D-024 | Modules and packages with size limits / 模块与 package 划分及行数上限 |
| D-026 | Credentials live in `secrets_dir`, read by one module / 密钥放在 secrets_dir，由单一模块读取 |
| D-045 | Sessions work in shared clones of the mirror / 会话在镜像的共享克隆里工作 |
| D-077 | Prefer mainstream libraries; self-check before a new dependency / 优先用主流库，新增依赖先自查 |
| D-078 | Module dependency rules checked by program, not review / 模块依赖规则由程序检查，不靠评审 |
| D-102 | Short per-session TMPDIR / 每个会话使用短的 TMPDIR |
| D-136 | Keeper: supervision, auto deploy, rollback / keeper：看护、自动部署、回滚 |
| D-221 | Coder runs the L0 script before finishing / coder 收工前先跑 L0 脚本 |
| D-299 | First cost overrun is auto-raised, no ping / 首次费用超限自动提高上限，不打扰 owner |
| D-313 | SysV IPC for embedded Postgres via a patched srt / 内嵌 Postgres 通过打补丁的 srt 使用 SysV IPC |
| D-329 | `foreman ship` behaviour: red check, revert gate, dry run / ship 的红测、回退检查与 dry-run |
| D-331 | Merged is not live: track the live version / 合并不等于上线：跟踪线上版本 |
| D-335 | Prod access, for windows only (D-648) / 生产访问，仅限窗口（D-648） |
| D-480 | Keeper checks notify the owner only / keeper 检查只通知 owner，不动手 |
| D-490 | Web console is a separate loopback process / web 控制台是独立的 loopback 进程 |
| D-499 | Configurable `tmp_root` (RAM disk) / 可配置的 tmp_root（内存盘） |
| D-519 | `ship --check` pre-flight / ship --check 预检 |
| D-545 | srt patch for dependency installs / 为依赖安装给 srt 打补丁 |
| D-566 | Superseded decisions move to the archive / 被取代的决定移入归档 |
| D-576 | Old decision ranges frozen in shards / 旧编号段冻结为分片 |
| D-587 | Save goroutine stacks when the loop stalls / 主循环卡住时保存 goroutine 栈 |

## 14. Where to go in the code

| You want to understand | Start at |
|---|---|
| Commands and entry point | `cmd/foreman/main.go` |
| How the pieces are wired | `internal/app/wire.go`, `internal/app/daemon.go` |
| The state function | `internal/pipeline/state` |
| The scheduler | `internal/pipeline/sched` |
| Sandbox policy | `internal/sandbox/policy` |
| Deploy and watch | `internal/keeper` |
| Ship | `internal/ops/ship` |
