# keeper 提案（草案，待 owner 定）

keeper 负责三件事：合并后自动部署、看护服务（挂了拉起）、版本回滚。
它取代 agent-crew 的 `crew cap` 与 `crew host up`。第一个服务是 foreman 自己，然后是 optdesk 的三个服务。

## 现状（agent-crew，只读摸底 2026-11-30）
- 声明：agent-crew 仓库里的 services.toml，按服务写 way/build/run/health/env/deploy_paths/deploy_hold_paths/busy_check/migrate_check。
- 部署：每个服务一个 bare clone，每次部署 `git worktree add releases/<sha>`，在里面完整构建（含 node_modules），切 `current` 软链，tmux 里重启，健康检查连续 3 次通过算成功，失败自动回滚。
- 看护：tmux 会话 + keeper 进程每 15 秒拉起挂掉的服务，限频退避；keeper 靠 Terminal 登录项启动。
- 代码量：cap 相关 6.4k 行，测试 12.5k 行。
- 问题：
  1. 没有清理旧版本的代码：scheduler 曾累积 960 次部署，release 目录靠手动删；optdesk 目录下还有 38 个手动备份二进制。
  2. scheduler 与 serve 是同一个仓库同一次提交，却各自完整构建一遍（每份约 550MB）。
  3. 构建命令里写死了 go/node/pnpm/uv 的绝对安装路径，升级工具链就坏。
  4. keeper 要登录后手动启动；部署失败从终端发起时不回滚；host 自动部署没有测试。
  5. 合并由 crew 的 gate 触发部署；改成 foreman 合并后，这条触发链就断了。

## 设计
1. **声明兼容**：读同样格式的 services.toml（只支持 host 方式；docker、own 以后再说），放在 foreman 的 config/ 下，迁移时原样拷贝 optdesk 的三段。新增字段只有 `keep`（保留版本数，默认 5）与 `build_share`（同仓库同提交的服务共用一次构建）。
2. **构建与版本**：
   - 每个仓库一个构建工作区（复用，增量），工具版本来自项目的 mise.toml，不写绝对路径。
   - 构建产物（例如 bin/ot、web/dist）拷进 `releases/<sha>/`，不再整份工作区当版本。scheduler 与 serve 共用一次构建。
   - `current` 软链切换方式不变（与 crew 兼容，迁移期可以互相回退）。
   - 每个服务只保留最近 `keep` 个版本，加上当前与上一个成功版本，其余自动删除。
3. **部署触发**：foreman 合并 PR 后，按 `deploy_paths` 判定受影响的服务，自动部署。
   - 命中 `deploy_hold_paths`（数据库迁移）时不部署，发 Telegram 结构化提问（D-134 的 B 类：数据），owner 选"部署"或"等一等"。
   - `busy_check` 在构建前与切换前各跑一次；忙就等，不打断任务。
   - 健康检查连续通过算成功；失败自动回滚到上一个成功版本，并发通知。
   - 限频：同一服务失败后冷却 1 小时；每小时最多 10 次部署。
4. **看护**：
   - keeper 是 foreman 二进制里的一个子命令（`foreman keeper`），服务是它的子进程，不再用 tmux。
   - 服务挂了按退避拉起（5 次/10 分钟，之后 5 分钟起翻倍到 60 分钟并通知）。
   - 日志写文件，超过上限轮转，deploy 记录也轮转。
   - 健康检查连续失败 5 分钟就重启，每小时最多 2 次。
5. **foreman 自己**：
   - keeper 看护 foremand：挂了拉起。
   - dev/v1 的 CI 通过后，keeper 构建新版 foreman、等没有会话在跑、切换、重启、检查 `foreman status` 正常；不正常就回滚。
   - keeper 与 foremand 是同一个二进制：keeper 发现二进制变了就重新执行自己。
6. **开机启动**：keeper 用一个 launchd LaunchAgent（KeepAlive）启动，开机或登录就跑，不再需要手动开终端。服务本身不进 launchd，由 keeper 管。
7. **权限**：
   - 自动部署只对声明了 `deploy = "auto"` 的服务；首次部署、停止服务、改 env 与密钥、数据库迁移由 owner 决定。
   - keeper 不读密钥内容，只把密钥目录路径传给服务（与 crew 相同）。
8. **迁移步骤**（每个服务单独切换，可以回退）：
   1. foreman 自己（新部署，不涉及 crew）。
   2. optdesk-serve（无忙检查，最简单）。
   3. optdesk-scheduler（有忙检查与迁移保护）。
   4. optdesk-pyside（健康检查依赖 IB 网关登录，要单独处理"网关没登录不算部署失败"）。
   切换一个服务：crew 那边对它设 `deploy = "owner"` 并停止看护，keeper 接管同一目录与 `current`。

## 规模估计
非测试代码约 2.5–3.5k 行（crew 6.4k）；不做 docker、own 服务，也不做看板按钮与 Telegram 口令重启流程。

## 需要 owner 定
1. **launchd**：agent-crew 的规则禁止用 launchd 管服务。本提案只用一个 LaunchAgent 启动 keeper（服务仍由 keeper 管），是否同意？不同意就沿用 Terminal 登录项。
2. **optdesk 服务默认自动部署**：合并后自动上线（迁移类仍问你）。还是先保留手动，观察一周再开？
3. **main 分支的角色**：foreman 从 dev/v1 自动部署，main 改为每周快照，还是别的安排？
4. **迁移顺序**：按上面 1→4，每切一个观察一天，可以吗？
