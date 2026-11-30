# 开发计划（v1）

本文件整份重写、不追加（owner 2026-11-30：要有条理，不要流水账）。决定写进 spec/decisions.yaml（只追加）；
本文件只写"现在在哪、下一步、卡在谁"。

## 目标

foreman 无人值守地开发被管项目（当前 optdesk、foreman-sandbox）：owner 只提需求、做产品决定和少数审批。

## 路线图：按"无人值守"分层

| 层 | 做到后 | 缺什么 | 节奏卡在 |
|---|---|---|---|
| L1 合并后自动上线 | 合并即部署，不需要 owner 在终端 | keeper v1：从 agent-crew 拆出服务看管与部署，optdesk 三个服务交接 | keeper 提案的 3 个 owner 决定；逐服务交接时 owner 在终端停旧的 |
| L2 foreman 自身可恢复 | 进程挂掉或机器重启后自动恢复；坏版本自动回滚 | foreman 作为 keeper 的第一个服务（替代 nohup 启动的临时二进制） | 与 L1 同批 |
| L3 foreman 自身的故障有人处理 | "等待开发会话"不依赖开着的对话 | keeper 启动的维护会话（开发会话方式：分支 → ci/* → 门禁 → keeper 部署）；处理不了由 keeper 发 Telegram | 放最后；需要单独的权限范围与预算 spec |
| L4 生产问题自动成为需求 | 不再由开发会话查日志、写需求 | 生产信号（data_check 发现、健康检查错误）进入收件箱 | owner 2026-11-30：先维持现状，刻意后放 |

原则：每一层由更简单、更少变化的下一层看管；最底层 keeper 是纯程序，只由 owner 升级。
foreman 管被管项目；foreman 自己由开发会话方式修改（不让 foreman 修 foreman）。

永久留给 owner：数据库迁移、新增访问权限的批准、keeper 升级、产品决定、推送 main。

## 现在（2026-11-30）

已在生产运行：optdesk 的需求经收件箱 → planner/coder → 评审 → L0 → CI → squash 合并（R-optdesk-7..12）；
救援流程首次实战（R-8）。

本周已落地的保护与节制：
- CI 门禁（D-115/D-118）+ GitHub 分支保护：dev/v1 规则集、main 经典保护（对管理员也生效）；CI 只在 ci/** 跑（D-117 改 C-06：每包 ≤180s、作业 ≤10min，超限即失败）。
- 无效结果带出状态与会话说明（D-116）；access_request 的分级与授予暂缓。
- GitHub 轮询节流与只在分支变化时推送（D-119）；资源历史、status 显示、异常消耗告警、需求费用 hold（D-120）。
- 会话上下文写明运行目录（D-121；Telegram 首次提需求时 intake 写错位置）。

## 进行中 / 等 owner（每次合并或状态变化时更新）

更新：2026-11-30 11:10 +08
- 进行中：optdesk R-14（jobs 的 [schedule] 解析去重，清理计划第 5 块）——第 3 步编码中。
- 进行中：每日简报、只跟踪项目、本地敏感词表（D-124/D-125）——子代理第二轮。
- 下一个：出站隐私闸门（D-126）：推送 diff、PR 文本、Telegram、CLI 输出全部由程序过 privguard，类型强制。优先于其他 foreman 任务。
- 已完成：optdesk R-13（网关状态每个 tick 写入）已部署并验收，两个网关均有记录；发布目录清理完成（三个服务共删除 1995 个旧版本）。

## 下一步（按顺序）

1. 收尾：D-119/D-120/D-121 上线后重启 daemon；owner 从 Telegram 重发 B5 需求，观察 intake 全流程。
2. 资源清单补全（新决定）：GitHub 官方限额（按用户共享 5000/h、二级限额）写入 resources.yaml；git 网络操作计数；
   claude 会话开启官方 OTel（逐次调用的 token/费用，带 role/req 属性）；交互会话用量纳入统计；预测与异常用窗口百分比与 token，不用美元。
3. keeper 提案：读 agent-crew 中 host 服务相关代码，定"搬还是重写"；兼容现有 services.toml 规则；去掉旧弊病
   （非原子锁、共用 tmux 服务端、releases 不清理、busy 检查不全、TTY 当权限、半成品 restart_asks）；交接顺序 foreman 先。
4. 评审价值测量一周（owner 同意）：每次评审的花费、发现数、是否属实、每需求评审轮数；之后再决定增量评审等改动。
5. 诊断器（D-122，owner 2026-11-30）：程序持有可配置的只读权限（读日志、读生产数据），按配置读取、脱敏后交给 AI 分析；模型会话本身不持有凭据。
   落地前的过渡：开发会话经 owner 同意用 optdesk 只读账号查询（只 SELECT、内容不进 PR），foreman 自动会话不给。
   找 owner 一律是选择题：问题、现状、原因、方案与优缺点、推荐（D-122 已落到 intake 与 rescuer 提示词）。
6. 需求入口按大小分（owner 2026-11-30）：大需求 owner 在项目窗口里聊透后定稿，经"定稿"技能转成 draft.json 放进收件目录；
   小需求 Telegram 一句话，intake 自己补全；bug 先查证据、复现再修（依赖诊断器）。
7. 文档每日整理（LSM 式，owner 提议）：合并时追加"改了什么"，每日压缩进正式文档并检查文档与代码是否脱节；keeper v1 之后做。

## 现在不做

- access_request 的分级、owner 批准与授予（D-116）：等第一次真实申请。
- L4 生产信号自动进收件箱。
- 维护会话（L3）在 keeper 之前。
- 评审策略调整：等一周数据。

## 已知技术债（待核实是否仍成立，处理前先核对）

- 资源：RES-DISK/INODES/MEM/GH-ACTIONS 无读数；告警未写入需求反馈报告（反馈报告未实现）；`foreman resources` 命令与 web 资源页未做。
- 稳健性：planner 运行中 hold 变化或崩溃窗口的租约残留；stalled 阶段告警；再预热只在 Compose；srt 违规记录（violations.jsonl）未接。
- spec 未实现部分（2026-11-29 核对）：反馈报告、上下文补全（discoveries、资源、profile）、检查阶段的验收执行、运维（备份、自更新、nightly）。
- 被管项目文档与代码脱节：评审抓到过（R-6、R-7），见下一步 5。

## 历史

第 1–2 阶段（探测、地基 T1–T11）与 M1 场景、逐层真实可运行（第 1–6 层）均已完成，细节见 git 历史中本文件 2026-11-28 的版本与 spec/decisions.yaml。
