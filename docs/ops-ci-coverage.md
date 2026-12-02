# CI 覆盖（运维说明，D-192）

目的：项目 CI 在 PR 上跑的每一项，本地 L0 要么跑同样的命令，要么写明为什么不跑。
这样首轮 CI 才不会因为本地没查过的东西而失败。

## 配置

项目文件 `projects/<p>.toml` 里每个 CI 检查一个 `[[ci]]` 表（样例见 `config/examples/projects/example.toml`）：

- `l0`：foreman 在每次 L0 里于检出根目录运行的命令（可含 `{base_sha}`）。
- `same_as`：语言 L0 已经在跑的同一条命令。
- `waive`：L0 不跑的原因（要求写原因）；`waive_until`（YYYY-MM-DD）可选：不写就一直有效（owner 的决定不会变成每月的待办），写了就到那天为止，过期即缺口。
- `workflow` / `job` / `step`：对应 `.github/workflows` 里的文件、job id、步骤；只写 `job` 即覆盖整个 job。只写 `name` 时按 job 或步骤的名字匹配。
- 三选一；都没有就是缺口。

## 缺口与提醒

- 缺口 = 有 `[[ci]]` 行但没有 l0/same_as/waive；或没有任何 `[[ci]]`；或 workflow 的某个 job/步骤没有对应的行。
- 清单来自默认分支的 `.github/workflows/*.yml`，只读取解析，从不执行；matrix 算一个 job，复用的 workflow 不展开，checkout/setup/cache/upload 类步骤忽略。含 secrets、`${{ }}` 或联网的命令不给 l0 候选。
- 新项目（onboarding OB-19）有缺口则不通过，消息里逐条列出缺口和可直接粘贴的 `[[ci]]` 候选。已通过 onboarding 的项目继续收需求，每天提醒一次（静默时段顺延）；默认分支的 CI 清单有变化时通知一次。解析失败只通知，不拦截。
- `foreman status` 里没有 `[[ci]]` 的项目显示“CI 覆盖：未启用”。

## 自动化与未自动化（OB-13）

- 自动：读取 workflow、列出缺口、生成候选 `[[ci]]` 文本、提醒。
- 候选命令来自 workflow 文本，foreman 从不直接运行。owner 把它贴进 `[[ci]]` 的 `l0` 后，执行 `foreman onboard <项目>`：OB-13 的基础 L0 会用真实沙箱启动器把这些命令原样跑一遍，失败时报告写出失败的命令。

## 首轮 CI 失败

- 没有 l0 的 job 首轮 CI 失败：立即通知。
- 有 l0 的 job 在 7 天内首轮 CI 失败两次：通知“漂移”（每个窗口一次）。
- 失败的名字对不上任何 job：列为“未识别”。
