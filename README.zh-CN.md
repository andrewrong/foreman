# foreman

[English version](README.md)

foreman 是用 Go 写的、由程序驱动的 AI 开发流水线。你交给它一个需求，它负责规划、在沙箱里运行 coder 与 reviewer 模型会话、跑检查与 CI、合并、部署，并核对服务确实已经上线。流水线是由代码驱动的状态机，而不是由模型驱动：模型负责写代码和评审代码，但接下来做什么、什么被允许、何时停下，都由程序决定。

owner 通过 Telegram、一个小型 web 控制台和终端窗口与它交互。

foreman 与同名的 Ruby Procfile 工具 "foreman" 以及 theforeman.org 都没有关系。

## 状态：请先读这一节

- 这是个人工具：单一 owner、单台机器。它作为"如何构建带闸门的 AI 开发流水线"的**参考实现**分享出来，不是产品，**不承诺任何支持**。
- macOS 是唯一端到端使用的平台。CI 在 Linux 上只跑单元测试，其他都没有在那里验证。
- 守护进程发给 owner 的消息（Telegram、`foreman status`）是中文。
- 0.x 版本：配置和 spec 可能随时发生不兼容的变更。
- 没有任何遥测。foreman 只访问下文"网络目的地"列出的服务。
- 流水线无人值守地运行，可以在没有人参与的情况下合并和部署。在任何重要的环境里运行之前，请先读 [SECURITY.zh-CN.md](SECURITY.zh-CN.md)。

## 整体结构

```mermaid
flowchart LR
  owner[Owner] --> tg[Telegram]
  owner --> web[Web console]
  owner --> win[Terminal windows]
  tg --> fd[foremand daemon]
  web --> fd
  win --> fd
  fd --> sess[Sandboxed coder and reviewer sessions]
  fd --> gh[GitHub]
  fd --> keeper[Keeper deploy and watch]
  keeper --> svc[Managed project services]
  sess --> model[Model API]
```

一个常驻进程 `foremand`（`foreman daemon`）持有全部状态，以及 GitHub 与 Telegram 的全部凭据。模型会话在另一个沙箱里运行，看不到这些凭据。细节见 [docs/architecture.zh-CN.md](docs/architecture.zh-CN.md)。

## 你需要什么

| 项目 | 用途 | 是否必需 | 说明 |
|---|---|---|---|
| Go 1.27 | 构建 foreman | 是 | `go.mod` 写的是 `go 1.27.5`；`mise.toml` 固定同一版本 |
| `claude` CLI | coder 与 reviewer 会话 | 运行真实会话时必需 | foremand 在 PATH 上找不到 `claude` 就拒绝启动 |
| `srt`（sandbox-runtime，macOS 上用 seatbelt） | 会话沙箱 | 运行真实会话时必需 | 必须设置 `sandbox.srt_path`，且该二进制必须存在 |
| srt 的两个本地补丁（`tools/srt-sysv-patch.sh`、`tools/srt-depdirs-patch.sh`） | 项目里的内嵌 Postgres；`node_modules` 下的依赖安装 | 可选 | 每个补丁只对其编写时所针对的 srt 版本有效；见 SECURITY.zh-CN.md |
| GitHub 细粒度 token | 所有 GitHub 访问 | 是 | 只由 foremand 持有，从 `secrets_dir` 读取 |
| 模型 token | 会话 | 是 | 从 `secrets_dir` 读取，并被有意传进会话 |
| Telegram bot 与 chat id | 给 owner 的通知与需求录入 | 可选 | 没有 token 或 `chat_id` 时，通知和录入都关闭 |
| `mise` | 各项目的工具链 | 建议 | 项目工具链版本来自项目自己的 `mise.toml` |
| `docker` | 用 docker compose 部署的项目 | 可选 | 只用于以 docker 方式声明的服务 |
| `safehouse` 与 `herdr` | 需求对应的 owner 窗口 | 可选 | 窗口代码用它们包裹会话；在 owner 的机器之外未经验证 |
| 内存盘 | 加速 `ship` 与构建 | 可选，未经验证 | 为它提供了 `tmp_root` 与缓存上限配置；没有任何东西要求必须有 |
| Node 与 pnpm | 构建 web 控制台 | 可选 | 没有它们二进制也能构建；控制台会显示占位页 |
| ruby、gitleaks、pre-commit | 开发 foreman 本身 | 仅开发时 | `tools/testtrace.rb`、密钥扫描钩子 |

## 快速开始（诚实版）

foreman 需要大量宿主机准备工作。下面的步骤只能让你到达"可以查看它"的状态；要运行真实会话，还需要沙箱、token 和项目配置。

```sh
git clone <this repository> && cd foreman
go build -o bin/foreman ./cmd/foreman     # 或：go install ./cmd/foreman
bin/foreman version
```

- web 控制台是可选的。`web/dist/.keep` 让没有 node 时也能构建成功；此时二进制提供 `web/unbuilt.html`。
- 示例配置在 `config/examples/`（`runtime.toml`、`notify.toml`、`roles.toml`、`projects/example.toml`）。守护进程从 `FOREMAN_HOME` 读取配置；必填的 owner 配置键包括 `secrets_dir`、`parallel.workers` 和各个 `sandbox.*` 路径，缺失时配置加载会拒绝启动。
- `foreman onboard <project>` 运行项目准入检查；`foreman onboard rehearse <project>` 演练接入流程。不带参数运行 `foreman` 可查看命令列表。

## 接下来读什么

- [docs/architecture.zh-CN.md](docs/architecture.zh-CN.md)：进程模型、分层、需求生命周期、沙箱、spec 导读。
- [SECURITY.zh-CN.md](SECURITY.zh-CN.md)：信任模型、暴露给模型的内容、自主程度、加固建议。
- `spec/`：权威规格；从 `spec/constitution.yaml` 开始读。
- [docs/README.zh-CN.md](docs/README.zh-CN.md)：其余文档的索引。

## 网络目的地

foremand 访问模型 API（claude harness 用 `api.anthropic.com`）、GitHub（API 与 HTTPS 上的 git）和 Telegram Bot API。沙箱里的会话只能访问策略允许的主机：模型主机、项目语言对应的包仓库，以及项目自己声明的主机。没有遥测，也没有更新检查。

## 使用条款

foreman 以自动化方式驱动一个模型 CLI。请自行核对你的 Claude 订阅或 API 条款，确认这种自动化使用对你是否被允许。这是你自己的责任，不是 foreman 的责任。

## 参与贡献

欢迎提 issue。本仓库由它自己的流水线开发，所以 pull request 可能不会被合并。

## 许可证

Apache-2.0，见 [LICENSE](LICENSE)。
