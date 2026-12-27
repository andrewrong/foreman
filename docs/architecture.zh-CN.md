# 架构

[English version](architecture.md)

本文是一份 30 分钟的导览，讲 foreman 是怎么构建的，面向从没见过这个仓库的工程师。文中每一条结论都来自写作时的代码或 spec；没能确认的地方会明说。权威是 spec（`spec/`）；本文与 spec 不一致时，以 spec 为准。

## 1. 系统上下文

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

- **foremand** 是唯一的常驻守护进程（`foreman daemon`）。它持有数据库、调度器、GitHub 与 Telegram 的凭据，以及会话启动器。
- 其他 `foreman` 子命令（`status`、`cancel`、`answer`、`ship` 等）通过 Unix socket 与它通信。一个 loopback TCP 监听只提供 `/health` 与 `/lifecycle/*`。
- **Web 控制台**（`foreman web`）是独立进程。它只监听 loopback、只接受 loopback 来源、对 POST 检查同源，并把白名单内的 GET 请求代理到守护进程的 API（D-490）。
- **keeper**（`foreman keeper`）监管 foremand 和被管项目的服务，部署已合并的改动，并回滚失败的部署。
- **会话**是在沙箱里运行的模型任务（coder、reviewer、intake）。它们从不直接访问 GitHub 或 Telegram，由 foremand 代办。

## 2. 进程模型

只有一个二进制 `foreman`。`foreman daemon` 子命令启动 foremand，它读取 `FOREMAN_HOME`。内部有一个调度器，周期性地遍历活跃的需求。每个 tick 查看每个需求的状态，决定下一步，并在资源闸门允许的范围内启动会话（`parallel.workers`、费用与速率限制）。

状态存放在 SQLite（`modernc.org/sqlite`，无 cgo）：`global.db`（需求、运行、提问、配置版本）、`work.db` 与 `ci.db`。每个数据库只有一个写入者；迁移有版本。

最关键的纪律是 **C-01：只有 `Transition` 写状态**。状态函数是纯函数：给定当前状态和一个事件，返回下一个状态和一组 effect。迁移事务只碰数据库（TX-1）。之后由一个 reconciler 幂等地执行外部动作（启动会话、调用 GitHub、发消息），并把结果作为新事件送回。因此，崩溃发生在任何位置，留下的都是守护进程可以接着往下走的状态。

主循环卡住时，loopback 的 `/health` 返回 503，守护进程会先把全部 goroutine 栈存到文件里，这样 keeper 重启后现场证据不会丢（D-587）。

## 3. 模块分层

foreman 按模块和层组织。规则写在 `spec/design/modules.yaml`，由 `internal/repocheck` 里的测试强制执行（模块导入、package 大小、禁止全局可变状态）。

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

最重要的规则：

- 模块只能导入其 `uses` 条目里列出的模块；低层绝不导入高层（D-078）。
- **只有 `cli` 模块组装具体实现**（`internal/app` 是组装根）。其余部分都只依赖自己定义的小接口。`pipeline` 不导入 `stage` 或 `role`；`stage`、`role`、`prod` 返回事件值，由调度器交给 `Transition`。
- 访问 GitHub 只经过 `internal/forge`（它是 GitHub 客户端库的唯一导入者），访问模型只经过 `internal/harness`（C-10）。
- 只有 `internal/secrets` 打开密钥目录下的文件（MD-5）。
- 大小限制（C-03）：一个 package 非测试代码最多 3000 行、测试最多 4500 行，单文件最多 600 行。具名例外写在 `modules.yaml` 里（例如 `internal/app`、`internal/sandbox/launch`、`internal/pipeline/sched`、`internal/stage/check`）。

## 4. 需求生命周期

需求是 owner 提出的一个工作单元。它的 blueprint 流程（`spec/design/state-machine.yaml`）有以下主要状态；失败路径只做了概括，没有全部画出。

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

说明：

- 派发按费用、依赖、租约的顺序做守卫。另有几个暂停状态（`hold_turns`、`hold_review`、`hold_env`、`hold_guardrail`）等待 owner。
- coder 报告 ok 之后，**程序自己重跑 L0 检查**；不信任 coder 的自述。
- 检查或 CI 失败会把需求送回 `queued` 进入修复轮；最多 2 轮修复，第二轮用新会话。反复失败则进入 `handed_off`，owner 可以让它继续。
- 上限（初始值，来自状态机 spec）：费用上限 5 美元（首次超限自动提高，D-299）、coder 轮数上限 100、基础设施重试 4 次，退避 1、5、15、30 分钟、CI 延长 12 次。
- **部署与核对不在这个状态机里。** `done` 之后，由 keeper 部署，另有一条按需求的"上线"记录跟踪运行中的服务是否包含这次合并（D-331）。已合并不等于已上线。

## 5. 一个需求的完整过程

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

1. **录入。** owner 在 Telegram 里发 `/new`。intake 会话把对话整理成存在数据库里的草稿。owner 用按钮确认。
2. **规划。** 草稿按 intake 协议校验（验收项、估计规模），需求进入队列。
3. **L0 准备。** coder 开始之前，在沙箱内准备好项目的工具链与依赖。被管项目的环境问题往往出在这一步。
4. **Coder。** coder 会话在自己的会话仓库（守护进程镜像的共享克隆）里工作。它拿到一个运行项目 L0 检查的脚本，可以自检（D-221）。
5. **检查。** foremand 在 coder 的分支上重跑 L0。这是权威闸门。
6. **Reviewer。** 独立的 reviewer 会话阅读改动，批准或要求修改。
7. **CI 与合并。** foremand 推送分支，经 `internal/forge` 开 PR，等待 CI 后合并。如果基线移动了，回到等待 CI。
8. **部署与核对。** keeper 构建声明了 `deploy = auto` 的服务，原子切换 `current`，检查健康，服务没有稳定下来就回滚。结果会通知 owner。

## 6. 角色与 harness

模型只通过 `internal/harness` 使用，它有适配器接口（`api`）、驱动 `claude` CLI 的 `claude` 适配器、`agy` 适配器，以及测试使用的 `scripted` 适配器。角色提示词在 `prompts/<role>.md`，语言 profile 在 `profiles/`（都嵌入二进制）。`role` 模块里是 intake；improver 计划在 v2 做。coder、reviewer 与 merge 是 `internal/stage` 里的阶段。

每次运行都有程序组装的 `context.md`，并返回由程序校验的结构化结果（`spec/design/protocol-run.yaml`）。无效结果计入上限并重试。

## 7. 工作区与 worktree

foremand 为每个被管仓库保留自己的镜像（`repo.git`）。会话在镜像的自有克隆里工作（`clone --shared`，D-045），所以会话只能改自己的仓库；镜像与集成 worktree 在沙箱里不可写。集成（合并到目标分支）在 foremand 自己的 worktree 里进行。

## 8. 沙箱与信任边界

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

沙箱是 `srt`，macOS 上用 seatbelt。策略（`internal/sandbox/policy`）按运行生成设置：允许的域名、可写路径（运行临时目录、自己的会话仓库、短临时目录、缓存）以及拒绝读取的路径（owner 的 home、密钥、数据库、配置、inbox、日志）。会话环境由白名单构造；里面仅有的凭据是模型 token 与声明的测试凭据。完整情况与局限见 [SECURITY.zh-CN.md](../SECURITY.zh-CN.md)。

## 9. 检查与闸门

- **L0** 是每个项目、每种语言的一组命令（lint、构建、测试；由 `profiles/` 里的 profile 和项目配置定义）。它在沙箱里运行，没有模型 token。
- **Review** 是模型会话；**CI** 在 GitHub 上运行；**合并**经由 forge。
- **护栏**（`spec/guardrails.yaml`，D-039）：需求的真实 diff 命中所列路径（例如宪法或护栏清单本身）时，合并前需要 owner 批准（`hold_guardrail`）。
- 仓库级检查（`internal/repocheck`）以普通 Go 测试的形式强制执行：package 大小、模块依赖、测试里不用真实时钟（C-05）、不执行 `gh` 等。
- spec lint（`internal/spec/lint`）与状态表检查（`smcheck`）让 spec 与测试保持一致；`tools/testtrace.rb` 保持 `spec/tests.yaml`（从 spec 条目到测试名的追踪表）最新。

## 10. 通知与提问

`internal/notify` 收发 Telegram 消息（发给 owner 的消息是中文）。**提问（ask）**是带按钮、发给 owner 的结构化问题（例如"提高费用上限吗？"）；答复会变成一个事件。录入只接受一个已配置 chat id 的消息。`foreman note` 命令与 `note` package 让会话和 owner 留下可以推到 Telegram 的简短笔记。

## 11. 生产访问

`foreman prod <project> ...` 在 foremand 内部执行（D-335）。只有 owner 窗口能调用；流水线会话没有生产访问（D-648）。它可以列出服务、查看日志、执行 SQL、发 HTTP 请求和截图，并留有审计记录。对声明为只读的数据库，SQL 必须是一条 `SELECT` 或 `WITH` 语句，在只读事务（Postgres）或只读且 `query_only` 的连接（SQLite）里执行。它不是数据库角色；见 SECURITY.zh-CN.md。

## 12. 部署、ship 与自举

foreman 开发 foreman。同一条流水线也在本仓库上运行；keeper 部署结果。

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

- `foreman ship` 在临时 worktree 里把 worker 分支合并进开发分支，依次经过红测、回退检查、快闸门与慢闸门（size、死代码、advisor 评审、相关测试、真实沙箱测试），然后推送 `ci/*` 分支、等待 CI，CI 通过后才推送开发分支（D-329）。`foreman ship --check` 运行同一份代码但不推送（D-519）。
- keeper（`spec/design/keeper.yaml`，D-136）从开发分支 CI 通过的头部部署 foreman 自己，并在 `deploy_hold_paths` 允许时部署其他服务。它构建到 `releases/<sha>/`，原子切换 `current`，保留几个旧版本。发现自己的二进制被替换且没有部署在进行时，它会重新执行自己。
- 健康检查以及错误激增、磁盘、静默检查只通知 owner，从不重启任何东西（D-480）。

## 13. Spec 导读

`spec/` 是唯一的权威来源；代码跟随 spec，而不是反过来。

- `spec/constitution.yaml`：C-01 到 C-14，硬性不变量，注入到每个 AI 会话（C-01 只有 Transition 写状态；C-03 大小限制；C-04 模块依赖方向；C-05 测试不用真实时钟；C-08 凭据；C-09 隐私；C-10 GitHub 只经 forge、模型只经 harness；C-13 每次运行一份配置快照；C-14 优先用现成库）。
- `spec/design/*.yaml`：按领域划分的设计文档（模块、状态机、access、配置、keeper、协议、生产访问、接入、forge、ops 等）。
- **决定**编号为 `D-nnn`，只追加。新条目加在 `spec/decisions.yaml` 末尾；被取代的条目移入 `spec/decisions-archive/`，较旧的活跃编号段冻结在 `spec/decisions/D-001-200.yaml` 与 `D-201-400.yaml`（D-566、D-576）。三处合为一个决定集合；一个 id 只出现在一个文件里。每条决定写明强制执行它的测试（`enforced_by`）。
- `spec/tests.yaml` 把 spec 条目追踪到 Go 测试名；名为 `test:foo-bar` 的测试对应 `TestFooBar`。spec lint 检查每个表格行与 effect 都有测试。

### 代表性决定

| Id | Gist (English / 中文) |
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


## 14. 代码里从哪里读起

| 想了解 | 从这里开始 |
|---|---|
| 命令与入口 | `cmd/foreman/main.go` |
| 各部分如何接线 | `internal/app/wire.go`、`internal/app/daemon.go` |
| 状态函数 | `internal/pipeline/state` |
| 调度器 | `internal/pipeline/sched` |
| 沙箱策略 | `internal/sandbox/policy` |
| 部署与看护 | `internal/keeper` |
| Ship | `internal/ops/ship` |
