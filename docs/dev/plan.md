# 开发计划（v1）

本文件整份重写、不追加。只写变化慢的内容：目标、路线图、下一步顺序、不做清单、技术债（D-124 ⑤）。
进度（进行中的需求、等 owner 的事、费用）由程序生成：`foreman status` 与每日简报（D-124 ③），这里不写。
决定写进 spec/decisions.yaml（只追加）。

## 目标

foreman 无人值守地开发被管项目（当前 optdesk、foreman-sandbox）：owner 只提需求、做产品决定和少数审批。

## 路线图：按"无人值守"分层

| 层 | 做到后 | 现状（2026-11-30） | 还缺 |
|---|---|---|---|
| L1 合并后自动上线 | 合并即部署，不需要 owner 在终端 | keeper v1 已上线（D-136） | optdesk 三个服务（serve、scheduler、pyside）从 agent-crew 交接给 keeper，每接一个观察一天，owner 在终端停旧的；交接方案正在编写，尚未开始 |
| L2 foreman 自身可恢复 | 进程挂掉或重启后自动恢复；坏版本自动回滚 | foremand 由 keeper 看护，部署失败自动切回 | 开发会话推 dev/v1 后执行 `foreman deploy foreman`（keeper 不轮询 dev/v1） |
| L3 foreman 自身的故障有人处理 | 不依赖开着的对话 | D-138 ①②③：同一失败重复即救援；foreman 缺陷暂停需求、F 类询问、新版本自动恢复 | keeper 启动的维护会话 |
| L4 生产问题自动成为需求 | 不再由开发会话查日志、写需求 | 刻意后放（owner 2026-11-30） | 生产信号进收件箱 |

原则：每一层由更简单、更少变化的下一层看管；最底层 keeper 是纯程序，只由 owner 升级。
foreman 管被管项目；foreman 自己由开发会话方式修改（分支 → ci/* → 门禁 → dev/v1 → keeper 部署）。

永久留给 owner：新增访问权限的批准、keeper 升级、产品决定、推送 main，以及破坏性的数据库迁移（D-171 起，向后兼容的迁移由声明了 migrate 的服务在合并后自动执行）。

## 下一步（按顺序）

1. 文档整理（D-143，LSM 式）：合并提交就是追加日志；每日简报在 plan.md 落后合并时写「plan.md 落后 N 次合并」，
   并报告文档脱节（路径不存在、引用已取代的决定；CI 的 `go test ./internal/spec/...` 同样检查）。
   现由开发会话压缩：看到落后行后，按 dev/v1 上上次改 plan.md 之后的合并提交重写本文件与受影响的设计文档，作为独立提交。
   之后：keeper 定时启动维护会话接手压缩；testtrace 的 not_in_code 接入简报。
2. optdesk 三个服务交接给 keeper（L1）：方案编写中，尚未开始。
3. 评审价值测量一周：每次评审的花费、发现数、是否属实、每需求评审轮数；之后再决定增量评审等改动。
4. 诊断器（D-122）：程序持有可配置的只读权限（日志、生产数据），脱敏后交给 AI 分析；会话本身不持有凭据。
   过渡期：optdesk 的问题先交给 optdesk 项目会话查。
5. 需求入口按大小分：大需求 owner 在项目窗口聊透后经"定稿"技能进收件目录；小需求 Telegram 一句话由 intake 补全；
   bug 先查证据、复现再修（依赖诊断器）。
6. 资源清单补全：GitHub 官方限额写入 resources.yaml；git 网络操作计数；claude 会话开启 OTel；预测用窗口百分比与 token。

并发：runtime.toml `[parallel] workers = 3`。2026-11-30 没有需求排队等名额，瓶颈在需求供给，不加。

## 现在不做

- access_request 的分级、owner 批准与授予（D-116）：等第一次真实申请。
- L4 生产信号自动进收件箱。
- 评审策略调整：等一周数据。

## 已知技术债（处理前先核对是否仍成立）

- 资源：RES-DISK/INODES/MEM/GH-ACTIONS 无读数；`foreman resources` 命令与 web 资源页未做。
- 稳健性：再预热只在 Compose；srt 违规记录（violations.jsonl）未接。（planner 租约残留与停滞告警已由 D-172 处理）
- spec 测试缺口（`ruby tools/testtrace.rb` 的 not_in_code）：
  - 未做：acceptance-executed-in-check、context-hides-superseded-discoveries、feedback-report-generated、nightly-flaky-rerun。
  - 部分做：context-pack-lists-resources、guardrail-reviewer-metric-split、project-not-served-until-onboarded。
  - 已取代或推迟，测试名待 owner 决定是否退役：access-request-routing、digest-redacts-local-terms、guardrail-improve-evidence、web-no-github-import。
  - 数据库自动备份已做（每小时，保留 7 份，D-047 ②）。
- sandbox.read_paths 空列表被当作未设置（D-085 后工具链来自 mise，空列表应合法）。
- 接入检查：OB-7 已满足（两个仓库都有密钥扫描 workflow）；optdesk 的 mise.toml 是否声明 uv（OB-9，未声明则 python L0 跳过）无法从本仓库核对，以 `foreman onboard optdesk` 的结果为准。
- 被管项目文档与代码脱节：评审抓到过（R-6、R-7）；D-143 只覆盖 foreman 自身的文档。

## 历史

第 1–2 阶段（探测、地基 T1–T11）、M1 场景、逐层真实可运行（第 1–6 层）已完成，细节见 git 历史与 spec/decisions.yaml。
2026-11-28..30 的决定 D-115..D-147 见 decisions.yaml：CI 门禁、隐私出站闸门（D-126、D-127、D-132）、项目接入（D-133）、
结构化询问（D-134）、语言 profile（D-135）、keeper（D-136）、PR 正文（D-137）、重复失败（D-138、D-160）、
服务与 keeper 的 HTTP 协议与排空式部署（D-140）、Run 生命周期与静默（D-141）、文档整理（D-143）、简报列出技术暂停（D-144）、OB-7 读工作分支（D-145）、OB-5 只有注释即通过（D-146）、check 阶段 L0 低优先级（D-147）、Run 启动确认后才是 running 与 work.db 触发器（D-148，排空死锁）。
