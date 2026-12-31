# foreman — 开发会话规则

> Rule file for the AI sessions that develop this repo; `.local/` references are owner-local and may not exist.

foreman 是 agent-crew 的 Go 重写：程序驱动的 AI 开发流水线。spec/ 是唯一权威来源。

- 与 owner 交流用中文（包括工具调用之间的进度说明）；必要时用英文术语

## 先读
- spec/constitution.yaml（C-01..C-13，硬约束）
- spec/design/modules.yaml（模块、package、依赖方向、行数上限）
- 当前任务在 docs/dev/plan.md 中引用的 spec 条目；只读这些，不要通读全部 spec
- 本机路径在 .local/paths.md（不进仓库）

## 写代码
- 语言：代码、注释、提交信息、测试名、日志、给模型的提示词用英文；spec 中英文均可；给 owner 看的文字（Telegram 消息、foreman status 输出）用中文
- Go 1.27，module 路径 github.com/<owner>/foreman；只在 modules.yaml 列出的 package 里写
- package 非测试 ≤ 3000 行、测试 ≤ 4500 行、单文件 ≤ 600 行（C-03；modules.yaml 点名的 owner 批准例外除外，D-181）
- 先写测试再写代码：先把任务要求与所引 spec 的每一条（含状态表每行列出的每个 effect）列成清单，逐条写出会失败的测试
  （断言下游实际拿到的内容，而非仅状态迁移），跑出红，再写代码到绿；报告附"条目 → 测试 → 红/绿"，没有测试的条目算未完成（owner 2026-12-03）
- 测试里禁止 time.Sleep 与真实时钟，用 internal/clock（C-05）
- 禁止的测试：只断言 mock 被调用、grep 源码或文案、断言常量等于自身（C-07）
- 测试名与 spec/tests.yaml 一致：test:foo-bar → TestFooBar，写在对应 package
- 访问 GitHub 只经 internal/forge，访问模型只经 internal/harness（C-10）
- 不执行 gh 命令（check:no-gh-exec）；GitHub 用 HTTP 客户端
- 能用主流库就不自己写（含手写系统调用、解析器、协议客户端）。需要新的直接依赖时按 D-077 自查，
  并在 spec/design/modules.yaml 的 deps 登记表加一条——这是允许的 spec 改动，不需要先停下报告

- 不得擅自新增常驻或定时的后台进程（launchd、登录项、cron、守护进程、常驻监控），子代理同样适用；
  定时的事用 foremand 自己的定时，做不到才先问，owner 明确同意后才装（owner 2026-12-30）
- launchd 启动的脚本不得执行 foreman 二进制（路径每次发版都变，macOS 会重新索要卷访问权限，D-629）
- 项目要 SysV IPC（内嵌 Postgres）：access.sysv_ipc + tools/srt-sysv-patch.sh 生成的 srt（D-313）
- srt_path 与 srt_sysv_path 指向的副本都经 tools/srt-browser-patch.sh，沙箱内不能启动 /Applications 的浏览器（D-712）

## 改 spec
- spec 与代码冲突时停下，报告冲突，不要自行改 spec 迁就代码
- decisions.yaml 只追加：新条目用 supersedes/amends，旧条目只改 status（F7、F8）；superseded 移入 spec/decisions-archive/，合为一个决定集合（D-566）
- 旧 id 段冻结在 spec/decisions/D-首-尾.yaml，与 decisions.yaml、archive 合为一个集合；新条目仍只追加到 decisions.yaml（D-576）
- decisions.yaml 新条目（D-203 起）末行写 `    # end D-nnn`；两分支并行追加由 union 合并，合并后重跑 testtrace --write，编号撞了后合并方改号
- 改完运行：go test ./internal/spec/...（spec lint 与状态表检查）；ruby tools/testtrace.rb --write </dev/null
- 所有 ruby 调用都加 </dev/null（否则可能等待 stdin 卡住）
- YAML 里不要用裸 yes/no/on/off 作取值，会被解析成布尔

## 隐私（仓库公开，C-09）
- tracked 文件、commit message、PR 文本里不得出现：用户目录或外接卷绝对路径、
  真实邮箱、用户名、主机名、IP、token。本机路径只写在 .local/
- 提交前运行：git grep -nE '/[U]sers/|/[V]olumes/|/[p]rivate/tmp|@gmail' -- . ':!spec/design/privguard.yaml' ':!AGENTS.md'
- 提交身份用仓库已配置的 noreply 身份，不要改 git config

## 凭据
- 不读取、不打印任何 token 文件内容；只允许在命令里以 $(cat 文件) 注入请求头
- 不登录任何服务，不读 agy-home、~/.ssh、~/.config/gh 下的凭据
- GitHub PAT 只授权 foreman-sandbox 仓库；可改 workflow，但触及 .github/ 的需求合并前需 owner 批准（D-436）

## git
- 每个任务一个分支 task/<编号>-<短名>，从 design/v1-spec 或其后的开发分支切出
- 只在任务要求时 commit；不 push、不开 PR、不合并（由 owner 或 Opus 会话决定）
- commit message 末尾加协作者行（由会话提供）

## 完成任务时
- 改动包的 go build 与 go test 通过，go vet 无输出，gofmt -l . 无输出（全量由 CI 跑）
- 提交前运行 tools/deadcode-new.sh（约 7s）：列出相对 origin/dev/v1 新增的不可达函数，规则同 ship 的 deadcode 闸门
- 它有输出就删掉该函数或接上调用，否则 ship 会失败
- 报告前 fetch 并 rebase origin/dev/v1；只做 gofmt -l、改动包的 go vet 与 tools/deadcode-new.sh，不运行 foreman ship --check（D-604）；全量验证在 GitHub CI
- 本机测试只跑改动的包；e2e 只按 -run 跑相关用例；命令前缀 foreman cpu -- 套 CPU 预算，例如 foreman cpu -- go test ./internal/x/（D-604）
- 报告：做了什么、对应的 test 名、哪些 spec 条目没能满足及原因、遗留问题
- 不确定的地方写进报告，不要猜测后当作事实
