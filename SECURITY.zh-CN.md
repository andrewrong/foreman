# 安全

[English version](SECURITY.md)

foreman 会运行 AI 写的代码，并且可以在没有人参与的情况下合并、部署它。本文说明它保护什么、不保护什么，以及运行之前你应该做什么。

## 报告漏洞

请使用本仓库的 GitHub 私密漏洞报告（Security 标签页下的 "Report a vulnerability" 按钮）。不要为漏洞公开提 issue。只支持默认开发分支的 `HEAD`，修复尽力而为。这是单人维护的个人项目，不承诺响应时间。

## 范围与非目标

- foreman 是单 owner、单机器的。它**不是**多租户：不在不同 owner 之间做隔离。
- 它没有经过独立审计。
- 沙箱限制模型会话能读什么、写什么、连到哪里。它是一种缓解手段，不是证明。

## 信任模型

| 可信 | 不可信 |
|---|---|
| owner 以及 owner 的配置（`FOREMAN_HOME` 配置、项目文件、`secrets_dir`） | 模型输出（代码、提交文字、结果、笔记） |
| 你自己构建的那个版本的 foreman 二进制与 spec | 被管项目的仓库内容 |
| | 被管项目引入的依赖 |
| | CI 日志与工具输出 |
| | 会话抓取的网页内容 |

右栏的一切都按"可能有恶意"对待。设计依赖三件事：状态迁移由程序而不是模型决定；会话在沙箱里运行且环境最小；真正有权限的凭据永远不进入会话。

## 各角色能看到和做什么

此表来自 `internal/sandbox/policy`、`internal/app/wire.go` 与 `spec/design/access.yaml`。

| 角色 | 可写 | 可读 | 网络 | 环境里的凭据 |
|---|---|---|---|---|
| foremand（不在沙箱里的守护进程，以 owner 的用户身份运行） | `FOREMAN_HOME` 下的全部内容 | `FOREMAN_HOME` 下的全部内容，包括 `secrets_dir` | 模型 API、GitHub、Telegram | GitHub token、Telegram token 与模型 token（从 `secrets_dir` 读取） |
| Coder 会话 | 自己的运行临时目录、自己的会话仓库、短临时目录、缓存目录 | 会话仓库，以及 `sandbox.read_paths` 中的工具链与系统路径；拒绝读取：owner 的 home、`sandbox.deny_roots`、`secrets_dir`、db、config、inbox、logs | 只能访问策略允许的主机（模型主机、项目语言对应的包仓库、项目声明的主机） | 模型 token；项目声明的测试凭据 |
| Reviewer 会话 | 与 coder 相同的机制 | 与 coder 相同的机制 | 与 coder 相同的机制 | 模型 token；声明的测试凭据。两个角色在沙箱层面的差异我没有核实，所以这里不写 |
| L0 与检查运行（项目的测试命令） | 相同机制 | 相同机制 | 相同机制 | 没有模型 token：L0 运行 AI 写的代码，永远拿不到它 |
| Owner 窗口 | owner 为该窗口配置的 safehouse 档案所允许的内容 | 同左 | 同左 | 以别名传入的模型 token；见下文 |

Owner 窗口是 owner 为某个需求打开的终端会话。它在 `safehouse` 下用自己的档案运行（`internal/ops/window`），不受上面的会话策略管辖，它的具体限制来自那份档案，本文没有审阅这份档案。

会话的环境是从零开始、按显式白名单构造的（`Policy.Env()`）；守护进程自己的环境从不被复制进去。

## 凭据

- GitHub token 与 Telegram token 只由 foremand 持有，从 `secrets_dir` 读取。沙箱里 `secrets_dir`（以及项目的 `dsn_from` 目录）既不可读也不可写。
- **有意的例外：**模型 token（foreman 专用、可吊销的 token）以及项目明确声明的测试凭据会被放进会话环境，因为没有它们会话无法工作。会话能读到的任何东西，也都能发送到沙箱允许它访问的任何主机，所以请使用可以吊销、且设有消费上限的模型 token，并且只声明不具备生产权限的测试凭据。
- GitHub token 或模型 token 读不到时，foremand 拒绝启动。Telegram token 缺失时，通知直接关闭。

## 沙箱

会话在 `srt`（`@anthropic-ai/sandbox-runtime`，macOS 上用 seatbelt）下运行。配置按每次运行生成：允许的域名、默认关闭的本地端口绑定、文件系统的允许与拒绝列表。

- 配置缺少 `sandbox.srt_path` 或 `sandbox.deny_roots` 时，foremand 拒绝启动；`srt` 二进制无法解析时，启动会话会失败。`srt_path` 为空是一种直通模式，只用于脚本化的测试会话；claude 适配器会拒绝它。
- foreman 携带三个对 `srt` 的本地补丁，以脚本形式放在 `tools/`。每个都复制 srt 的 `node_modules` 目录树并修改其中一个文件；找不到预期代码时都会失败；都是针对 srt 0.78 编写的。
  - `srt-sysv-patch.sh` 增加 System V 共享内存与信号量的 seatbelt 规则，内嵌 Postgres 需要它。srt 没有对应的配置项。只对设置了 `access.sysv_ipc` 的项目使用。
  - `srt-depdirs-patch.sh` 让依赖安装可以在 `node_modules` 下写入 srt 始终拒绝的目录名（例如 `.vscode`、`.idea`）。`.git/hooks` 与 `.git/config` 仍然被拒绝。
  - `srt-browser-patch.sh` 禁止会话启动 `/Applications` 里的浏览器（Chrome、Chromium、Edge、Brave）。
  如果你不运行需要前两个补丁的项目，就不需要它们。

## 自主程度：没有人参与时会发生什么

对于 owner 提交的需求，流水线在没有人工步骤的情况下依次经过这些闸门：coder 会话、权威的项目检查重跑（L0）、reviewer 会话、CI，然后合并。对配置了 `deploy = auto` 的服务，keeper 在合并后部署，检查健康状况，服务没有稳定下来就回滚。实际 diff 命中 `spec/guardrails.yaml` 所列路径（对 foreman 自身而言，例如宪法）的改动，合并前要等 owner 批准。涉及 `deploy_hold_paths` 的改动不会自动部署，keeper 会改为询问 owner。

防止失控的限制：每个需求的费用上限、每个会话的轮数上限、有限的修复轮数、带退避的有限重试，以及等待 owner 的暂停状态。生命周期见 [docs/architecture.zh-CN.md](docs/architecture.zh-CN.md)。

停止的方法：`foreman cancel <requirement>` 放弃一个需求；停掉 keeper 与 foremand 进程则停掉一切。吊销 GitHub token 会停掉全部 GitHub 访问。

## 生产数据访问

`foreman prod` 让 owner 窗口对项目声明的数据库执行查询。流水线会话（coder、reviewer、intake）没有 `foreman prod`，接触不到线上数据（D-648）。校验在 `internal/prod/sqlx` 里：

- 只读数据库只接受恰好一条 `SELECT` 或 `WITH` 语句。Postgres 还会在带语句超时的 `BEGIN READ ONLY` 里执行；SQLite 以 `mode=ro` 与 `query_only` 打开。行数与时间有上限。
- 这**不是**数据库层面的只读角色。一条绕过解析器的语句仍会以 DSN 里的凭据执行。请给 DSN 配一个只能读的角色，不要依赖解析器。
- 查询结果会进入窗口的模型上下文，进而可能出现在摘要、笔记和 Telegram 消息里。凡是你允许窗口查询的数据，都应视为可能离开这台机器。不要用这种方式暴露个人数据。
- 声明为 `access = rw` 的数据库跳过这些只读检查。

## 提示词注入

提示词注入是承认存在的剩余风险。会话手上有私有数据（源码、模型 token），读取不可信输入（仓库文件、依赖、网页、CI 输出），并且能连到外部主机。foreman 无法消除这种组合。目前的缓解措施：主机白名单；最关键的凭据（GitHub、Telegram）不在会话里；合并与状态由程序而不是模型控制；合并前有独立的 reviewer 会话和 CI；以及费用和轮数上限。足够有针对性的注入仍然可能让会话把它能读到的东西发出去。

## Telegram

Telegram bot 的消息不是端到端加密的。foreman 收发的一切都经过 Telegram 的服务器。请使用专用的 bot，并避免在它的报告里放敏感内容。

## 需求录入只认 owner

- 录入只接受来自一个已配置 `chat_id` 的消息；其他聊天的消息被忽略。没有 `chat_id` 时，录入与通知都关闭。
- inbox 目录在沙箱里既不可读也不可写。
- foreman 不会把 GitHub issue 或评论正文读进提示词。forge 客户端只会创建评论，没有读取它们的代码路径。pull request 的标题与作者只镜像进本地数据库，仅供控制台显示。
- 消息文本不写入日志，使用前会经过隐私守卫扫描。

## 加固建议

- 用专用的操作系统用户运行 foreman，最好用专用机器。
- 使用分支保护，使 token 不能直接推送到主分支；这样流水线必须经过 PR 与 CI 闸门。
- 为 foreman 单独创建一个 Telegram bot。
- 使用细粒度的 GitHub token，范围只限 foreman 管理的仓库。
- 使用可吊销、有消费上限的模型 token。
- 给生产数据库的 DSN 配只读角色。
