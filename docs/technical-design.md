# Frigate 技术设计文档

本技术设计定义 Frigate 的领域模型、API、版本绑定、执行调度与一致性约束。[配套 PRD](prd.md) 定义用户流程、页面交互和验收标准。浏览器访问服务器控制台，服务器通过 DshAdapter 调用 dsh，远程执行使用已验证的 dsh-remote。

设计版本：v1 讨论稿。日期：2026 年 12 月 11 日。multica 参照版本：`ace3bdba86ef77bbf9abd562f1d5454ea9eb3273`。

后续的 [Frigate × DSH 集成方案](dsh-integration.md) 补充了设置与鉴权、执行环境、运行协议、平台工具和验收步骤。本文保留 v1 设计基线。

## 1 设计原则与范围

Team、Work、评论协作、执行历史、状态与页面结构尽量沿用 multica。Agent 在此基础上增加统一的能力编辑器、可发布版本、独立调试和执行版本绑定。代码主要独立实现，参考局部实现与契约；本稿不要求复用完整 multica 仓库。

| 范围 | v1 约定 |
| --- | --- |
| Agent | 名称、Prompt、模型、Skills、MCP、知识来源、执行环境、记忆策略，草稿、测试、发布、归档 |
| Team | 一个队长 Agent、若干成员 Agent、成员职责、团队指令，队长统一协调 |
| Work | 目标、说明、负责人、状态、优先级、子 Work、评论、结果与附件 |
| 执行 | dsh 启动、会话关联、输出、结束、停止请求、重试与执行记录 |
| 交付形态 | 文本报告、文档、链接、文件、构建产物、测试报告、代码提交等 |
| 部署 | 浏览器前端、服务器后端、PostgreSQL；远程执行交给 dsh-remote |

不引入 multica 的项目管理体系、自定义工作流编辑器、自动化平台、聊天入口、社交通道、计费分析、桌面端和移动端。资源配置可以引用已有资源，不由本项目重新实现知识检索、长期记忆、插件运行或 SSH 基础设施。工作空间和账户边界在请求上下文中保留，v1 不扩展多租户管理产品。

### 与 multica 的对应关系

| Frigate | multica 对应 | 采用方式 |
| --- | --- | --- |
| Agent | Agent | 延续身份、指令、能力绑定和执行历史，增加完整发布版本 |
| Team | Squad | 对外改名为 Team；采用 leader 协调模式 |
| Work | Issue | 对外改名为 Work；保留目标、分配、状态、评论、子任务 |
| Run | AgentTaskQueue / AgentTask | 执行记录与 Work 分离 |
| 评论触发 | Comment trigger preview 与路由 | 保留分配触发、精确提及、回复路由、仅备注与触发预览 |
| 实时更新 | WebSocket + Query 缓存更新 | 沿用模式 |
| 执行适配 | daemon + Backend | 替换为服务器侧 DshAdapter 和已有 dsh-remote |
| Agent 开发 | 已有配置、Skills、MCP、Builder 等 | 统一为三栏编辑器，补齐草稿、发布、调试快照与版本绑定 |

本稿以 multica 的交互作为统一口径：分配默认可以启动；普通评论可按上下文触发；一个 Work 可有多个 Agent/线程的执行；子 Work 可选。无需为日常流程另建 dispatch、continue、submit、accept 等独立动作体系。

## 2 领域模型与关系

Agent 是稳定身份，其已发布版本描述可执行配置。Team 引用 Agent 身份和职责。Work 描述目标及协作上下文。Run 记录一次执行，保存实际使用的 Agent 版本和输入。评论表达讨论与委派，活动记录表达结构化变化。

```mermaid
flowchart LR
    A[Agent] --> D[可编辑草稿]
    A --> V[不可变 AgentVersion]
    T[Team] --> M[成员和职责]
    M --> A
    W[Work] --> T
    W --> A
    W --> C[子 Work]
    W --> B[执行版本绑定]
    B --> V
    W --> R[多次 Run]
    R --> V
    W --> N[评论与活动]
    R --> E[执行事件]
```

一个 Work 的负责人最多一个，可为 Agent 或 Team；参与执行的 Agent 可以有多个。被提及的协作者不因此成为负责人。一个 Agent 可加入多个 Team，同一 Team 内成员唯一。队长必须是成员。

### 公共字段与约束

持久实体使用 UUID；Work 另有可读标识，例如 `FRG-42`。时间保存为 UTC，界面按用户时区显示。可编辑实体使用 `revision` 防止覆盖；不可变版本另有业务版本号 `version_no`。归档保留历史。业务实体带 `workspace_id`；关联对象必须属于同一工作空间。

下述为逻辑数据模型，不是数据库迁移脚本。JSON 字段使用明确结构和 schema_version，不存无约束的整段启动命令。引用和状态由服务端校验。

### Agent 相关对象

| 对象 | 关键字段 | 约束 |
| --- | --- | --- |
| Agent | id、workspace_id、published_version_id、creator_id、archived_at、created_at、updated_at | 稳定身份；正式工作只可选择有已发布版本且未归档的 Agent |
| AgentDraft | agent_id、based_on_version_id、spec、revision、updated_at | 每个 Agent 一个当前草稿；包含全部编辑器字段 |
| AgentVersion | id、agent_id、version_no、spec_schema_version、spec、published_by、published_at | 发布后不可修改；版本号在 Agent 内唯一 |
| DebugSession | id、agent_id、draft_revision、spec_snapshot、created_by、created_at、closed_at | 创建时冻结草稿；不关联正式 Work |

名称、描述、头像和标签随 spec 发布。列表默认使用已发布版本；尚未发布时显示草稿并标明“未发布”。有新草稿时不覆盖正式版本的展示和执行语义。搜索使用当前展示版本的字段，可维护派生索引。

### AgentSpec

| 配置组 | 字段与含义 |
| --- | --- |
| identity | name、description、avatar_ref、tags；用于识别、选择及队长理解职责 |
| instructions | Markdown Prompt；长期角色、方法、约束、输出要求 |
| model | 模型引用、适用的模型选项；参数由适配器映射 |
| skills | Skill 引用、可用的固定版本、启用状态、配置参数 |
| mcp | 服务引用、启用工具范围、连接配置引用、凭据引用 |
| knowledge | 来源引用、访问范围、使用说明；可为已有资料或检索服务 |
| execution | dsh profile/执行目标引用、可选默认工作目录、环境配置引用、超时和并发约束 |
| memory | 长期记忆是否启用、资源/命名空间引用、读写策略 |
| extensions | 有 schema 标识的 dsh 适配扩展；不重复存储上述领域字段 |

资源本体与 Agent 绑定分离。共享配置条目可放在轻量资源目录中，按种类提供选择；资源编辑器属于配置功能，不要求建设独立平台。可版本化资源固定版本；动态服务和知识源记录引用及实际绑定，不保证冻结其外部内容。凭据保存为独立引用，不进入 Prompt、版本导出或普通执行日志。

长期记忆与会话不同：长期记忆可跨 Work；会话属于具体执行上下文。关闭长期记忆不妨碍同一 Work 的会话续接。v1 的知识和记忆提供引用与策略配置，具体加载和行为由现有执行能力承接。

### Team 与成员

| 对象 | 关键字段 | 约束 |
| --- | --- | --- |
| Team | id、name、description、instructions、avatar_ref、leader_agent_id、creator_id、revision、archived_at | 对应 multica Squad；v1 固定 leader 协调模式 |
| TeamMember | id、team_id、agent_id、role_description、position、created_at | team_id + agent_id 唯一；队长自动成为成员 |
| TeamActivity | id、team_id、work_id、run_id、trigger_comment_id、outcome、reason、created_at | outcome 为 action / no_action / failed；记录每轮队长判断 |

成员职责是该团队中的分工，不改写 Agent 的全局 Prompt，也不授予工具权限。替换队长时先加入新队长，再更新 leader；不能直接移除现任队长。v1 成员只包含 Agent，暂不复制 multica 的人类成员协作模式。

### Work、评论与产物

| 对象 | 关键字段 | 约束 |
| --- | --- | --- |
| Work | id、identifier、title、description、acceptance_criteria、status、priority、assignee_type、assignee_id、parent_work_id、owner_binding_id、execution_epoch、position、revision、created_by、archived_at | assignee_type 为 agent / team 或空；parent 关系不能成环 |
| WorkContext | work_id、inputs、metadata | 输入支持文本、链接、文件/目录引用；不要求代码仓库 |
| WorkComment | id、work_id、parent_comment_id、author_type、author_id、run_id、content、comment_type、revision、created_at、updated_at | comment_type 为 comment / note；提及使用结构化节点或精确 mention 链接 |
| WorkActivity | id、work_id、actor、type、payload、created_at | 状态、分配、子任务、结果选择、版本绑定变化等审计活动 |
| Artifact | id、work_id、comment_id、run_id、kind、name、content_or_ref、created_at | 支持文本、文档、链接、文件、报告、构建产物、提交引用 |

Work 的结果主要通过评论和产物交付，可用 `result_comment_id` 指向当前结果摘要。无需强制所有工作产生文件。上传附件与远端文件引用必须区分；只有可访问的引用展示下载入口。知识来源和 Work 附件也是不同对象：前者是 Agent 的长期配置，后者是这项工作的输入或产物。

优先级沿用 urgent / high / medium / low / none。标题、说明和验收标准可在开始后继续修改，修改形成活动；已启动 Run 保留原输入快照，后续评论或执行再接收新内容。

### 执行绑定、会话与 Run

| 对象 | 关键字段 | 用途 |
| --- | --- | --- |
| WorkExecutionBinding | id、scope_work_id、root_work_id、source_binding_id、kind、generation、owner_type、owner_id、team_snapshot、created_at | kind 为 owner / guest_team / direct_mention；版本与组织快照按协作上下文隔离 |
| BindingAgent | binding_id、agent_id、agent_version_id、role_snapshot | 同一上下文内同一 Agent 唯一；同一 Agent 在不同 Team 上下文可有不同职责 |
| ExecutionSession | id、binding_id 或 debug_session_id、work_id、agent_id、thread_id、agent_version_id、dsh_session_id、environment_fingerprint | 定义会话复用边界，避免不同线程或版本共享会话 |
| Run | id、purpose、work_id 或 debug_session_id、binding_id、agent_id、agent_version_id、team_id、is_leader_run、thread_id、trigger_type、trigger_comment_id、covered_comment_ids、status、config_snapshot、input_snapshot、session_id、retry_of_run_id、attempt、result、error、时间字段 | purpose 为 work / debug；两种归属互斥 |
| RunEvent | run_id、sequence、type、payload、created_at | run_id + sequence 唯一；文本、工具活动、状态和诊断的增量日志 |

purpose=work 时 work_id、binding_id、agent_version_id 必填且 debug_session_id 为空；purpose=debug 时 debug_session_id 必填，正式 Work/绑定/已发布版本字段为空，配置来自 DebugSession.spec_snapshot。ExecutionSession 同样区分正式版本与调试快照。

触发意图保存 target_work_id、binding_id、target_execution_epoch 与来源Run；Run保存所属Work的execution_epoch。取消范围操作推进对应Work的epoch，旧自动触发不得跨越该边界。

Run 另外保存 cancellation_requested_at、cancelled_by、failure_reason、execution_observation，分别表达停止请求、操作者、失败分类和状态待确认。是否已被模型读到需要执行端回执；只有完成输入组装时显示“已纳入本次执行”，不伪造已读。

幂等请求、待处理触发和实时事件投递可使用内部辅助表。它们保证状态写入与派发意图一同提交，不作为新的用户概念。

## 3 Agent 草稿 测试与发布

### 编辑与发布

创建 Agent 只建立身份和草稿，不启动 dsh。已有 Agent 的草稿以当前发布版本为基线。草稿保存采用 revision 乐观锁；发布指定期望草稿 revision，并在同一事务中创建不可变 AgentVersion、更新 published_version_id。

发布不等于启动或上线。它表示该配置可被新的正式工作采用。发布前展示与当前版本的差异：Prompt、能力绑定、模型、执行环境等。只检查已定义的配置结构与引用，不要求在本阶段重新验证 dsh-remote 能力。

发布状态为：未发布、已发布、有未发布修改、已归档。运行状态从 Run 和已有适配器可观测信息推导，与发布状态分开。没有观测结果时显示未知，不把“已发布”解释为远端在线。

历史版本只读。恢复旧配置采用“复制为草稿并发布新版本”，不修改旧记录。归档保留版本、Team 历史和 Run；归档前列出当前 Team 和未完成工作引用，要求先替换或处理，避免正在推进的团队失去执行者。

### 调试

三栏编辑器右侧提供多轮测试。创建 DebugSession 时冻结草稿 spec；测试发送会创建 debug Run，复用 DshAdapter、事件格式和日志组件。测试不创建正式 Work、不触发正式 Team 委派，平台协作工具不得通过调试身份改写正式工作。

草稿变更不影响已有测试；面板显示测试所用草稿 revision，并提供“用最新配置新建测试”。测试使用独立会话，长期记忆关闭或指向独立测试空间。测试依然会真实执行已配置工具，界面展示当前环境和能力；不把“测试模式”标成自动隔离工具副作用。

调试历史与正式执行分开保存，可清空会话或删除调试记录；保留周期作为配置项，不沿用参考图中固定“不保存”的文案。Prompt 全屏编辑、能力展开配置、测试日志与停止按钮均属于核心交互；AI 生成 Prompt 可后续添加。

## 4 Agent 版本与 Team Work 的绑定

Team 配置始终引用稳定 Agent ID。根 Work 首次触发执行时，在业务写入与触发意图同一事务内创建 WorkExecutionBinding、固定版本并生成Run：直接分配固定负责 Agent 的当前发布版本；Team 分配固定队长、成员名单、团队指令、角色描述及全部成员的当前发布版本。子 Work 默认继承该绑定。

| 事件 | 版本行为 |
| --- | --- |
| 保存 Agent 草稿 | 正式工作不受影响 |
| 发布 Agent 新版本 | 新绑定使用新版本；已有绑定和排队 Run 不变 |
| 修改 Team 成员或职责 | 新绑定使用新配置；已有绑定继续使用快照 |
| 评论追问、队长再唤醒 | 已有线程沿用原协作绑定；新负责人的顶层请求使用当前owner绑定 |
| 首次提及上下文外的 Agent 或 Team | 额外Agent建立direct_mention绑定；额外Team建立guest_team绑定并固定队长和成员版本；不改负责人 |
| 创建子 Work | 默认继承父绑定；独立改派只为该子Work建立新绑定，不改变父或兄弟Work |
| 重试失败 Run | 使用原 Run 的版本和已记录执行上下文，生成新 Run |
| 再次运行当前 Work | 使用当前绑定和最新 Work/评论内容 |
| 改派负责人 | 为后续执行建立新 generation；已有 Run 保留旧绑定，不被静默停止 |
| 已完成 Work 重新分配或重开 | 显式改派建立新绑定；仅改变状态重开则沿用原绑定；单纯历史浏览不改变版本 |

改派后的旧 Run 可以继续回报，但不能凭旧负责人身份覆盖新负责人的 Work 状态。旧 Team 链的后续唤醒标记为已被新分配替代；既有子 Work 的独立负责人和执行记录仍保留，界面提示其存在。需要一起停止时用户在执行日志中明确选择相关 Run。

显式重试旧 Run 仍使用原 Agent 和原版本，不要求恢复旧负责人，符合 multica 的历史 Run 重试语义。重试不改变当前负责人，也不恢复旧负责人的状态写权限；操作结果可回报为评论，状态变更需按当前归属校验。对已有 Work 升级版本的专门向导不属于 v1。

Work 的 owner_binding_id 指向当前负责人上下文；评论线程与目标的映射保留原 binding_id。临时邀请的 Team 使用独立 guest_team 快照，其成员角色不能混入负责人 Team。相同Work、当前owner binding generation、目标Team/额外Agent构成顶层临时邀请的复用键；再次顶层提及复用已固定上下文，不重新选择新发布版本。已有线程始终以自己的binding_id为准，不因owner generation变化切换。scope_work_id 标记绑定从哪个 Work 建立，root_work_id 只用于归组；子 Work 独立改派不修改父绑定。

同一条评论若多个 Team 角色解析到同一个 Agent，触发预览要求明确本次协作上下文后再发送，避免隐式拼接互相冲突的角色；普通重复提及仍只产生一次执行。

会话复用至少同时匹配 Work、Agent、讨论线程、协作绑定和执行环境。模型或环境配置不兼容时建立新会话，并记录原因。新版本不接管旧会话。

例如一个 Team Work 启动时固定“队长 v2、研究员 v3、文档助手 v1”。期间文档助手发布 v2，当前 Work 的后续委派和重试仍使用 v1；下一项新工作才采用 v2。

## 5 Work 与 Run 状态

### Work

沿用 multica 的七个内置状态，v1 不引入自定义状态目录。

| 状态 | 含义与行为 |
| --- | --- |
| backlog | 待整理/停放；分配时不自动启动 |
| todo | 待办；指定 Agent/Team 且未抑制启动时可入队 |
| in_progress | 目标正在推进，包括成员执行和队长等待结果 |
| in_review | 已交付，等待验收；Run 正常退出不自动等于到达此状态 |
| done | 人类已确认完成；v1 不引入外部 PR 等自动关闭集成 |
| blocked | 业务上有阻塞，评论说明需要的输入或条件；不等同于暂停进程 |
| cancelled | 业务上取消；不等同于所有正在执行的进程已经停止 |

通常为 todo → in_progress → in_review → done。backlog 是停放状态；blocked 表示工作原因；cancelled 表示放弃目标。状态变更沿用 multica 的字段更新 API，由服务端校验操作者、负责人范围和触发规则。人类可在属性栏改变状态；Agent 按职责推进目标，队长在整体目标达成后置为 in_review，done 留给人类。

Work 取消与停止执行分开。状态改成 cancelled 不宣称停止所有 Run；界面提供“取消工作”与“取消工作并停止相关执行”的明确组合操作。只有“取消工作并停止相关执行”组合操作才显式撤销所选范围的排队 Run 和待处理触发；普通状态更新不等同于该操作。当前执行的停止由 Run 控制处理，停止结果未确认时继续展示执行状态。子 Work 不因父状态变化被静默级联取消，组合操作必须列出范围。此交互延续 multica 的业务状态与进程控制边界。

### Run

v1 保留 queued → dispatched → running → completed / failed / cancelled。dispatched 表示服务端已领取并在启动 dsh；不引入全局 Work 排他锁。multica 的 deferred、waiting_local_directory 对应定时任务和本地目录调度能力，当前不采用。

停止请求用 cancellation_requested_at 和 UI“正在停止”表达，收到终态后才显示已停止。无法确定 dsh 是否启动或终止时，execution_observation=unknown，并保留执行槽位和去重约束；不把不确定性当成启动失败后盲目重试。

Run completed 只代表一次执行结束。结果评论和 Work 状态需要独立提交；队长派发成功后 Run completed，父 Work 仍然 in_progress。失败详情留在 Run；参考 multica，当 in_progress Work 已无其他活跃执行或等待重试时，可退回 todo。已明确设置的 blocked 或 in_review 不被普通失败覆盖。

手工重试 failed/cancelled Run 创建新记录。自动重试只覆盖适配器能确定“可以安全重新执行”的情形；dsh 已开始且结果不明时不自动重启。具体错误映射是适配实现契约，不重新研究远端能力。

## 6 触发规则与 Team 协作

### 分配与启动

沿用 multica：分配 Agent 或 Team 默认是执行触发，确认框展示将启动的 Agent、版本和环境；“暂不启动”保存负责人但 suppress_run=true。backlog 不因分配而启动；已有负责人时移出 backlog 到非关闭状态，也展示相同确认。普通标题/描述编辑不自行启动。

已完成或已取消的 Work 发生显式重新分配时，multica 仍可触发执行；Frigate 保留该能力并在确认框说明这是一次新的执行请求。自动迟到回报不具有同样授权，不因旧回报重新打开已关闭目标。

### 评论路由

| 输入 | 路由 |
| --- | --- |
| 精确 @Agent | 为该 Agent 建立评论触发；不改变负责人 |
| 精确 @Team | 唤醒该 Team 的队长；不改变负责人 |
| 回复 Agent 评论 | 继续交给该 Agent |
| 回复 Agent 已参与的线程 | 沿用线程的 Agent |
| 顶层普通评论，无显式目标 | 交给 Agent 负责人；Team 负责人则交给队长 |
| 用户回复另一位人类 | 不自动回退给负责人，需要显式提及 Agent/Team |
| /note 或仅备注模式 | 保存内容，不触发任何 Agent |
| 取消触发预览中的目标 | 本条评论不启动该目标，不改变长期配置 |

显式目标优先于负责人回退。一条评论提及多个不同 Agent 可产生多个 Run；同一 Agent 重复出现去重。普通文字 @名字不是可执行提及，编辑器写入结构化目标 ID。Frigate 外部名称使用 Team，内部解析同时保持清晰的 entity type。

评论发送前调用 trigger-preview；发送时服务端重新计算并检查上下文 revision。返回实际 enqueued、coalesced、suppressed、unavailable 等结果，避免预览被当作永久授权或事实。运行中默认提供“当前执行结束后处理”和“本次不启动”；实时插话仅在适配器明确声明支持时展示，本稿不要求验证该能力。

### 队长统一协调

1. 分配给 Team 时先唤醒队长，而非全体成员。

2. 队长读取 Work、最新讨论、团队职责与版本化能力摘要。

3. 队长用一条精确提及成员的评论委派，或创建 todo 且指定成员的子 Work。

4. 同一份工作只能选一条派发路径，不能既创建会自动启动的子 Work，又在父 Work 重复提及同一成员执行同一请求。

5. 队长记录 action / no_action / failed 及简短原因，派发后结束本轮。

6. 成员回报和问题按评论规则回到队长；全部子 Work 到达 done/cancelled 时唤醒父负责人。普通子 Work 状态变化不逐次唤醒。队长判断继续委派、汇总、要求补充或请求人类介入。

7. 整体目标达成后，队长发布结果评论，并将自己负责的父 Work 移至 in_review。人类验收为 done。

默认在同一 Work 内协作；子 Work 用于需要独立目标、负责人、状态或验收的工作包。无需为每一次交接创建子任务，不限制为固定的规划—执行—汇总 DAG。队长可检查子结果并继续安排，但 v1 不建立额外的强制“子任务自动验收”状态机。

队长自己的输出不唤醒自己。成员回报按 multica 的 leader 模式回到队长；显式提及其他执行目标时只触发明确目标，不额外重复启动队长。被 @Team 临时邀请的队长可以协调回答，但不得改写属于其他负责人的 Work 状态。详细路由集中在同一服务，预览和实际提交共用判断。

### 并发与去重

去重按 Work + 协作绑定 + Agent + 讨论线程/执行通道进行，不按整个 Work。包含协作绑定是版本扩展所需，避免改派后将旧线程请求合并到新版本执行。相同通道的待执行评论合并到 pending Run，并保存覆盖的评论 ID；运行中收到的新请求按用户选择延后处理。不同 Agent、不同线程可在并发额度内执行，使用各自会话。

队长唤醒持久化，可合并但不能丢失。被用户明确取消、被新负责人上下文替代的自动调度触发、或已处理的触发不可重复执行；用户显式回复旧线程仍可在原协作绑定中执行。服务重启后先核对已派发 Run，不直接再启动同一请求。每轮队长评价留下可见活动，no_action 正常结束，不额外发一条无意义评论。

## 7 API 契约

统一前缀 `/api`，资源命名为 agents、teams、works、runs。HTTP 方法、字段更新、评论预览、执行日志和重试语义尽量映射 multica；不承诺与其客户端二进制或 JSON 完全兼容。新增 Agent 开发接口明确区分于基线。

### 公共约定

- 身份与工作空间从认证上下文获取；运行中的 Agent 使用绑定 run_id、work_id、agent_id、版本和职责范围的调用身份，不能伪装人类或其他 Agent。

- 请求中的关联 ID 服务端校验。状态、负责人、版本等写入执行相应的领域校验，不允许直接写 Run 状态。

- multica 风格的资源 PUT 按字段更新：未提供的字段不变；明确支持清空的字段才接受 null。draft PUT 例外，为完整 spec 替换并带 expected_revision。

- 创建、发布、评论提交、重试和停止等可重发操作支持 Idempotency-Key；同键同请求返回原结果，同键不同正文返回冲突。

- 更新带 expected_revision；过期返回 409 revision_conflict，前端重新读取并提示合并。

- 查询使用 cursor、limit、next_cursor；日志按单调 sequence 增量读取。列表有稳定排序和ID兜底。

- 错误返回 code、message、details、request_id。常用错误包括 revision_conflict、agent_not_published、agent_archived、invalid_assignee、invalid_status_transition、run_not_retryable、execution_state_unknown。

- 会触发执行的写入返回 entity 与 trigger_result；后者列出目标、绑定版本、enqueued/coalesced/suppressed/unavailable 和原因。评论已保存但部分目标未启动必须能表达，不能在前端显示全部成功。

- preview 只读，返回上下文 revision、候选binding_id或只读context_ref、AgentVersion IDs与目标预测；提交携带preview_revision和selected_target_contexts。提交重新校验，结果以提交回执为准。配置或归属改变导致目标变化时，要求重新确认，不能默默扩大执行对象。

### Agent 与版本

| 方法与路径 | 请求与返回要点 | 归属 |
| --- | --- | --- |
| GET /agents | 关键词、标签、发布状态、归档过滤；返回当前展示身份、发布摘要和运行摘要 | 基线加发布扩展 |
| POST /agents | 初始 spec；原子创建 Agent 和草稿，返回 agent_id、draft_revision | 新版创建语义 |
| GET /agents/{id} | 身份、当前发布版本、草稿状态、能力摘要 | 基线加扩展 |
| GET /agents/{id}/runs | 关联正式 Run，支持状态与游标 | 对应原 tasks |
| POST /agents/{id}/archive | expected_revision；校验当前引用并归档 | 基线 |
| POST /agents/{id}/restore | 恢复可用身份，发布版本不变 | 基线 |
| GET /agents/{id}/draft | 返回完整 spec、based_on_version_id、revision | 统一草稿扩展 |
| PUT /agents/{id}/draft | 完整 spec、expected_revision；保存不执行 | 扩展 |
| POST /agents/{id}/publish | expected_draft_revision；生成版本并更新发布指针 | 扩展 |
| GET /agents/{id}/versions | 历史版本摘要、游标 | 扩展 |
| GET /agents/{id}/versions/{version_id} | 只读 spec 与发布信息 | 扩展 |
| POST /agents/{id}/draft/from-version | version_id、expected_draft_revision；复制版本为草稿，不直接发布 | 扩展 |
| GET /agent-resources | kind、关键词；查询可绑定的资源元数据和已知兼容配置 | 轻量配置扩展 |

Agent 的执行配置统一经 draft/publish 更新，不再提供绕开版本的 PUT 修改正式 Prompt。运行状态不允许通过上述接口直接设置。并发限制同时受全局服务端容量约束；AgentVersion 的声明不能扩大服务端允许范围。

### 调试

| 方法与路径 | 语义 |
| --- | --- |
| POST /agents/{id}/debug-sessions | expected_draft_revision；冻结该草稿，返回 debug_session_id 和快照信息 |
| GET /debug-sessions/{id} | 测试配置快照、消息和执行摘要 |
| POST /debug-sessions/{id}/messages | content、附件引用；在测试通道创建或按规则排队 debug Run |
| GET /debug-sessions/{id}/runs | 查询该会话的执行记录 |
| POST /debug-sessions/{id}/close | 关闭会话，阻止新消息执行；有活跃 Run 时提示先停止或明确请求一起停止 |
| DELETE /debug-sessions/{id} | 无活跃执行后清除调试记录；不影响正式 Work |

重置测试通过新建 DebugSession 表达，保留旧会话的配置归属。运行中的连续发送不并行复用一个 dsh session。调试停止复用 Run cancel API。

### Team

| 方法与路径 | 请求与返回要点 |
| --- | --- |
| GET /teams、POST /teams | 查询与创建；创建要求 name、leader_agent_id，可带 description、instructions、avatar_ref |
| GET /teams/{id}、PUT /teams/{id} | 详情与字段更新，带 expected_revision |
| GET /teams/{id}/members、POST /teams/{id}/members | 查询或加入成员，包含 agent_id、role_description |
| PATCH /teams/{id}/members/{agent_id} | 更新角色描述或显示顺序 |
| DELETE /teams/{id}/members/{agent_id} | 移除成员；现任队长需先替换 |
| GET /teams/{id}/members/status | 服务端汇总成员状态、当前工作与最近活动 |
| GET /teams/{id}/briefs | 预览队长和成员会收到的团队上下文 |
| GET /teams/{id}/activities、POST /teams/{id}/activities | 查询或写入队长评价；写入必须关联合法 leader Run |
| POST /teams/{id}/archive、POST /teams/{id}/restore | 归档与恢复，保留历史 |

Team 的独立成员接口对应 multica。创建表单可选成员时，允许 POST /teams 扩展为携带完整 members 并事务保存；这是减少部分保存失败的小范围实现改进，不改变业务交互。已发布有效 Agent 才能成为新 Team 的队长或成员。

### Work 评论与产物

| 方法与路径 | 请求与返回要点 |
| --- | --- |
| GET /works | 关键词、状态、优先级、负责人、parent_work_id、归档、游标 |
| POST /works | title、description、acceptance_criteria、status、priority、assignee_type/id、parent_work_id、inputs、suppress_run；按创建触发规则返回 Work 和 trigger_result |
| GET /works/{id} | Work、当前负责人、版本绑定摘要、子任务与执行摘要 |
| PUT /works/{id} | 字段更新，包含 status/assignee、expected_revision、suppress_run；同一事务处理状态、活动与触发意图 |
| POST /works/preview-trigger | 候选创建或更新字段；预测将启动谁、使用哪个版本及不启动原因 |
| GET /works/{id}/children | 查询子 Work；创建子 Work 使用普通 POST /works 并传 parent_work_id |
| GET /works/{id}/comments、POST /works/{id}/comments | content、parent_comment_id、comment_type、结构化提及、suppress_agent_ids、投递选项、preview_revision、selected_target_contexts；返回评论与实际触发结果 |
| POST /works/{id}/comments/trigger-preview | 评论草稿和线程上下文；返回目标及路由来源 |
| PUT /comments/{id}、DELETE /comments/{id} | 修改或删除评论；更新 revision。未执行的触发需重算/撤销，已执行输入不追溯改写 |
| GET /works/{id}/timeline | 合并评论、状态、分配、队长评价、Run 链接的时间线 |
| GET /works/{id}/artifacts、POST /works/{id}/artifacts | 查询或注册产物元数据，绑定 comment_id 和可选 run_id |
| GET /works/{id}/execution-binding | 当前 generation、Team 快照及 Agent 版本映射；历史由 Run 关联查询 |
| POST /works/{id}/archive、POST /works/{id}/restore | 归档/恢复记录；有活跃执行时需先明确停止，避免隐藏运行 |

Work 创建默认状态为 todo；UI 显示完整触发提示。选择 backlog 或 suppress_run=true 可保存而不运行。前端未提交表单的本地草稿与 Work 业务状态分开，不增设服务器 Work draft 状态。

“提交验收”由结果评论/产物加 status=in_review 表达；“确认完成”为 status=done；“要求修改”为评论加适当的状态回退与触发预览。它们可以做成前端复合操作，但各步骤均返回结果，失败时显示已保存部分；不宣称跨多个请求原子提交。无需引入另一套 submit/accept 生命周期 API。

### Run 与实时更新

| 方法与路径 | 语义 |
| --- | --- |
| GET /works/{id}/runs | 本 Work 的执行记录，可按需包含子 Work，返回归属标识 |
| GET /runs/{id} | 执行详情、Agent版本、输入覆盖、状态与错误 |
| GET /runs/{id}/messages | 标准化 transcript；对应 multica task messages |
| GET /runs/{id}/events | after_sequence、limit；日志增量及终态 |
| POST /runs/{id}/cancel | 幂等发起停止；返回已停止或正在停止，不虚构完成 |
| POST /works/{id}/cancel-executions | 明确的范围操作：scope=self/subtree、set_work_cancelled、expected_revision、可选dry_run；事务撤销该范围已存在待处理触发/排队Run并标记运行停止请求，返回影响清单 |
| POST /runs/{id}/rerun | 重试指定历史 Run；保留原 Agent、版本、触发上下文和 retry_of_run_id |
| POST /works/{id}/rerun | 无run_id时使用当前负责人和当前绑定、最新输入并新建会话；传run_id则重试指定历史执行，前端须明确两者区别 |
| GET /ws | 已认证 WebSocket；传递资源变更与日志更新通知 |

cancel-executions 是Frigate明确组合操作的服务端实现，区别于multica普通状态PUT。dry_run返回影响预览；提交按范围有序锁定Work并重新计算对象，推进execution_epoch、撤销既有待触发项、取消queued Run、设置已派发Run停止请求，同一事务保存。set_work_cancelled只在用户明确选择的范围内改业务状态。旧epoch的迟到回报保留，但不再次派发；后续显式人类请求可在新epoch发起工作。响应区分已撤销、已停止、等待停止和待确认，前端不通过逐个Run枚举假装完成整组取消。

常用事件包括 agent:published、team:updated、work:updated、comment:created、run:created、run:updated、run:event。事件包含 workspace_id、资源ID、revision/sequence。重新连接后先同步权威快照，并按 Run sequence 补齐日志；不要求 WebSocket 本身保证全部历史重放。TanStack Query 保存服务端状态；Zustand 只保存筛选、表单草稿、弹窗和布局。

## 8 后端组件与执行链路

```mermaid
flowchart TB
    U[浏览器] -->|REST| API[Go API]
    API --> CFG[Agent 版本与资源配置]
    API --> W[Work Team 评论服务]
    W --> TR[统一触发与版本解析]
    TR --> DB[(PostgreSQL 队列和业务记录)]
    DB --> S[调度器]
    S --> AD[DshAdapter]
    AD --> DSH[dsh 和 dsh-remote]
    DSH --> REM[远端 Agent 操作]
    AD --> EV[输出归一化与终态处理]
    EV --> DB
    EV --> RT[WebSocket 通知]
    RT --> U
```

Web 延续 React/TypeScript、Next.js 的页面组织方式；Go API 与 PostgreSQL 延续 multica 的技术方向。v1 为一个后端服务内的清晰模块，不先拆微服务，不为任务队列另加 Redis。运行能力仅由 DshAdapter 访问，业务模块不拼接 SSH 命令。

DshAdapter 的逻辑契约包括：接收一次不可变执行输入，启动 dsh，返回可关联的会话/执行标识，归一化输出，接收停止请求，报告观察到的终态或不确定状态。具体参数、输出和会话操作使用用户已验证的接入方式；本稿不虚构 dsh-remote 的命令行参数、恢复接口或机器探测能力。

一次执行的顺序为：在同一事务中校验预览、写入业务、解析或继承版本绑定、固定AgentVersion IDs、合并待处理输入并保存触发/队列 → 事务提交 → 队列领取和并发检查（不再选版本） → 冻结实际输入快照 → DshAdapter 启动 → 持久化事件与会话 → 终态归档 → 必要的队长唤醒 → 实时通知前端。

平台工具复用上述服务与身份校验：读取工作、发评论/精确提及、创建子 Work、改状态、注册产物、记录 TeamActivity。Agent 不直接写数据库。执行上下文组合平台协作协议、已发布 AgentSpec、Team 角色/指令、Work 输入、触发线程和相关执行摘要；工具授权由后端校验，不能仅依赖 Prompt 声明。

## 9 一致性与历史保留

| 场景 | 技术约束 |
| --- | --- |
| 重复发布 | 同幂等键返回同一版本；唯一 agent_id + version_no；期望草稿 revision 原子检查 |
| 重复提交评论 | 同请求只生成一条评论及一组触发结果 |
| 同通道合并 | pending 覆盖集合持久化；同一个评论不被同一 Agent 重复消费 |
| Agent并发 | 领取与容量检查原子执行；不同版本仍共享稳定 Agent 身份的有效容量约束 |
| 启动后连接中断 | 标记待确认，保留Run身份；不因超时直接创建另一份执行 |
| 服务重启 | 从数据库恢复队列与派发状态；先核对已派发记录，未知状态保持可见 |
| 迟到终态 | 终态提交带 run_id 与执行实例标识；拒绝旧实例覆盖新记录，保留诊断 |
| 配置更新 | 已发布版本与Run快照不可修改；凭据通过引用在执行时解析 |
| 改派 | 新generation用于后续负责人调度；旧Run历史与输出不删除，状态写权限重新判定 |
| 评论编辑删除 | 只撤销或重算未交付输入；已执行内容记录保留原输入快照 |
| 归档 | 保留关联记录；阻止新选择；明确处理正在推进的引用 |
| 日志清理 | 清理 transcript 不删除Run身份、状态、版本、触发和审计元数据 |

PostgreSQL 领取队列可参考 multica 的行锁和 SKIP LOCKED 模式；所有批量操作固定锁顺序。数据库状态是事实来源，实时事件只是通知。失败后的重试不保证外部工具操作可回滚，界面保留先前已产生的输出和产物。

## 10 前端职责与 PRD 对应

主导航为 Agents、Teams、Works，资源选择属于Agent配置内的入口。Agent详情与三栏开发工作台分开；Team页面沿用Squad成员/状态/工作布局；Work详情沿用Issue的目标、评论、子任务、属性侧栏与Execution log。

前端不得自行推断谁会被评论唤醒，也不得将模型成功退出推断为Work完成。共用服务端trigger-preview；分配和移出backlog共用确认组件。执行日志固定展示Agent及版本、触发来源、状态；重试按钮使用所选run_id，不替换成当前负责人。

资源配置表单使用AgentSpec schema；已发布spec只读，编辑写草稿。查询键包含工作空间和资源ID；版本详情键包含version_id。发布后更新Agent摘要与选择器，不清除已绑定Work的版本信息。调试会话键独立于正式Work。

## 11 验证矩阵与实施顺序

本节定义未来实现的验证要求，不在当前阶段执行测试或编写产品代码。

| 编号 | 场景 | 必须满足 |
| --- | --- | --- |
| T01 | 发布并发与重发 | 相同草稿发布只产生预期版本；首次派发与发布并发时，确认版本、提交回执和Run绑定一致，过期预览需重确认 |
| T02 | 版本稳定 | Team启动后成员发布新版本，当前Work及其子Work仍使用原映射 |
| T03 | 临时提及 | 额外Agent/Team各自固定版本和职责；改派后旧线程保持原绑定，新请求使用新绑定 |
| T04 | 分配与no-start | 默认分配入队；backlog和suppress_run不入队，返回原因 |
| T05 | 评论路由 | mention、reply、assignee fallback、note和抑制目标与预览一致 |
| T06 | 并发合并 | 同Agent同线程待处理输入合并；不同Agent/线程可独立运行 |
| T07 | 团队委派 | mention与子Work均可派发，重复同一请求不双启动 |
| T08 | 完成语义 | Run completed不改成Work done；队长交付in_review，人类done |
| T09 | 改派与历史重试 | 不自动停止旧Run；重试旧Run使用原Agent和版本、不恢复旧负责人权限 |
| T10 | 停止与未知状态 | 停止请求未确认不显示已停止，不确定执行不得重复启动 |
| T11 | 调试隔离 | 草稿快照固定；debug Run不改写正式Work/Team，不写正式长期记忆 |
| T12 | 断线刷新 | 界面从快照和sequence补齐状态、日志，不丢失或重复展示 |
| T13 | 修改评论 | 未执行触发重算，已执行输入历史不可追溯篡改 |
| T14 | 结果与附件 | 通用工作可只交付文本；文件引用不伪造为可下载附件 |

建议实施顺序：先统一领域schema与API契约；实现Agent草稿/发布/版本查询；接入现有dsh调用适配与Run记录；实现Work分配/评论/日志；实现Team leader路由；最后连接三栏调试、资源选择和完整页面状态。此顺序不包含重新验证dsh-remote能力。

## 12 基线 裁剪与扩展清单

| 分类 | 决定 |
| --- | --- |
| 沿用 | Work七态、分配默认触发与no-start、评论式路由与预览、同Work多Run、leader协调、子Work可选、执行日志、历史Run重试 |
| Agent扩展 | 统一AgentSpec、不可变发布版本、独立调试快照、Work版本绑定、三栏编辑器 |
| 配套扩展 | 当前结果摘要、通用产物引用、期望revision和幂等回执、未知执行观察状态；服务于新增Agent版本和通用执行需求 |
| 实现改进 | Team可原子创建成员；明确组合操作提供cancel-executions范围接口，避免前端枚举与新入队竞态；普通状态更新语义不变 |
| 裁剪 | 人类Team成员、direct handoff、自动化、聊天、外部渠道、自定义工作流、复杂权限矩阵、计费分析、多provider、桌面和移动端 |
| 暂缓 | 任意依赖图、子任务stage屏障、已有Work原地升级版本向导、资源市场、自建知识/记忆后台、实时插话的新增实现 |

Team仅采用leader模式是范围裁剪；Agent配置冻结是明确的新增业务约束。终态后的自动唤醒抑制（不撤销已存在Run，显式用户请求仍可执行）、调试工具权限和改派后的状态写权限属于Frigate边界设计，不能表述为multica源码逐项相同的实现。

上线前需要确定的运维参数包括日志/调试记录保留期、全局并发额度和单次执行默认超时；它们不改变本稿的数据关系和交互。账户认证与资源目录的具体提供方沿用部署环境另行接入，不阻塞核心领域设计。

## 13 参考实现索引

以下引用均来自本地 multica checkout，版本为文首提交。它们用于定位行为和结构，Frigate接口以本稿为准。

| 主题 | 参考 |
| --- | --- |
| Work状态与基础类型 | [issue.ts](/Users/zhouyuan/Develop/multica/packages/core/types/issue.ts:11) |
| Run字段与状态 | [agent.ts](/Users/zhouyuan/Develop/multica/packages/core/types/agent.ts:323) |
| Team成员和队长活动 | [squad.ts](/Users/zhouyuan/Develop/multica/packages/core/types/squad.ts:22) |
| 分配和暂不启动 | [assigning issues](/Users/zhouyuan/Develop/multica/apps/docs/content/docs/assigning-issues.mdx:14) |
| 评论路由和并发 | [mentioning agents](/Users/zhouyuan/Develop/multica/apps/docs/content/docs/mentioning-agents.mdx:24) |
| 队长协调与两种委派路径 | [squad briefing](/Users/zhouyuan/Develop/multica/server/internal/handler/squad_briefing.go:37) |
| Run停止和重试 | [tasks](/Users/zhouyuan/Develop/multica/apps/docs/content/docs/tasks.mdx:147) |
| Work API | [router](/Users/zhouyuan/Develop/multica/server/cmd/server/router.go:2435) |
| Team API | [router](/Users/zhouyuan/Develop/multica/server/cmd/server/router.go:2672) |
| Agent API | [router](/Users/zhouyuan/Develop/multica/server/cmd/server/router.go:2779) |
| Run API | [router](/Users/zhouyuan/Develop/multica/server/cmd/server/router.go:2920) |
| 分配触发确认 | [run confirm gate](/Users/zhouyuan/Develop/multica/packages/views/issues/actions/run-confirm-gate.ts:54) |
| 执行日志页面 | [execution log](/Users/zhouyuan/Develop/multica/packages/views/issues/components/execution-log-section.tsx:46) |

Agent三栏开发工作台同时参考用户提供的界面思路：身份和Prompt、能力配置、对话测试、保存草稿和发布更新。截图中的具体业务名称、模型名称与模糊区域不是本项目的需求。
