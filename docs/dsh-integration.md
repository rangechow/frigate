# Frigate × DSH 集成方案

**设计基线 · 2026 年 12 月 12 日**　适用于单工作空间、单调度进程的 Frigate。D1–D7 已落地到 Go 服务、Web 与独立 Runtime。具体支持范围、设计差异及外部环境待验项见[验收记录](dsh-acceptance.md)。部署配置见[操作指南](dsh-settings.md)。旧启动器保留 [v1 契约](dsh-launcher.md)。

**目标**　管理员在浏览器里配置一次模型和执行环境。用户创建 Agent 时选择已授权的资源，用草稿完成两轮真实对话，再把已发布的 Agent 编入 Team。每次派发都能解释用的是哪个版本、哪台机器、哪段会话、哪几条新要求，以及哪些平台操作已经成功。

| 评审主题 | 建议决定 |
| --- | --- |
| [产品与管理入口](#settings) | 保留 Works、Agents、Teams，在侧栏底部增加 Settings。首批开放 Runtime、Models、Environments、Credentials |
| [鉴权与密钥](#auth) | 浏览器登录 Frigate。管理员可绑定已有凭据或一次性提交新密钥。Agent 只引用资源。服务端本地启动 DSH 无需给浏览器另发 DSH 登录密钥 |
| [运行架构](#architecture) | Go 负责调度和业务，TypeScript Runtime 通过官方 SDK 驱动专用 Profile。每个 Run 独立启动，DSH 持久化会话 |
| [资源与执行计划](#plan) | 预览展示有效环境，派发时固定资源版本，启动前复核权限与实际工作区。凭据可轮换 |
| [执行协议](#protocol) | 旧入口继续使用 v1。新增显式启用的 v2，覆盖启动确认、动作回执、交互、停止和结果核对 |
| [团队协作](#collaboration) | 平台工具调用由 Go 逐次授权，正式写入返回回执。队长负责决策，Frigate 负责派发与唤醒 |
| [数据与 API](#api) | 复用现有资源目录和 Run 接口。密钥提交、交互应答、执行证据各自定义写入边界 |
| [实施顺序](#delivery)与[验收清单](#acceptance) | 第一条链路从设置模型到两轮草稿调试。真实远端、团队协作与故障处理分别验收 |

本文补充 [PRD](prd.md) 和[技术设计](technical-design.md)。沿用现有 Work 七态、发布版本、讨论线程和人工验收。新增范围包括全局设置、Work 环境覆盖、运行协议 v2 和运行中的审批与提问。保留已有 dsh-remote 部署，不自建 SSH 平台、插件市场、多提供方调度框架或常驻远端 Agent 服务。

<a id="settings"></a>

## 1　用户如何完成配置和派发

### 1.1　首次启动

1. **部署管理员准备服务。** 安装 Frigate、DSH、受支持的插件及 Runtime，指定受管的 DSH home、可用 Profile 和管理员身份来源。启动路径、可执行参数、插件安装和服务端权限上限归部署配置。
2. **管理员进入 Settings → DSH Runtime。** 页面读取本机版本、Profile、协议和能力报告。检查只读取配置，不发模型请求、不执行远端命令。缺依赖时给出具体缺项，浏览器仍可管理 Agent 草稿和 Work。
3. **选择模型。** 已检测到受管凭据时显示来源，可直接绑定。否则从 Models 进入 Credentials 创建凭据，再选择提供方、模型、支持的参数并设为默认。点击“测试连接”前说明目标与潜在费用。测试请求只用固定短输入，禁用工具和正式记忆。
4. **选择工作区。** 可以只启用一个受限本地目录完成调试。需要远端时，在 Environments 关联已有 dsh-remote 主机和目录，单独检查工作区绑定。跳过此步的用户仍可使用已配置的本地环境。
5. **创建 Agent 并测试。** 右栏展示草稿 revision、实际模型、目标、目录、工具范围和记忆策略。发消息前提示测试工具可能真实修改外部系统。两轮对话后可以发布，再从 Works 或 Team 发起工作。

已就绪的步骤可跳过。没有可用模型时仍能保存草稿、浏览历史和整理 Backlog。需要执行的入口给出缺项和处理人，普通用户看到“请联系管理员配置模型”，管理员获得直达设置的链接。

### 1.2　页面与信息边界

| 页面 | 主要字段与操作 | 失败或受限状态 |
| --- | --- | --- |
| DSH Runtime | DSH、SDK、Runtime 和插件版本，Profile，协议，支持的能力，默认模型与环境，全局并发和超时，重新检查 | 分开显示未安装、协议不兼容、缺少能力、可用。未检查显示未知。并发和超时不能突破部署上限 |
| Models | 提供方、受信任的服务地址、模型标识、推理强度等参数、凭据别名、默认模型、测试连接、停用 | “已配置”和“验证通过”分列。显示验证时间、失败类别和配置 revision，变更后旧验证结果失效 |
| Environments | 名称、本地或远程、工作区引用、允许根目录、默认目录、访问模式、并发上限、可使用范围、测试绑定 | 展示最后一次检查时间。工作区缺失、目录越界、无权限、连接异常分别提示 |
| Credentials | 别名、用途、来源、绑定对象、可写性、轮换时间、引用数。支持添加、轮换、停用、解除引用 | 已有外部来源显示管理位置。无写入能力时仅允许引用。删除前显示影响范围，引用未解除时阻止物理删除 |
| Agent 编辑器 | 选择模型、已授权的能力和默认环境。预览推理参数、目录、读写权限。调试与发布共用解析规则 | 禁用项保留名称和原因。旧引用待映射时突出显示。普通用户看不到密钥内容、服务器配置路径或任意启动参数 |
| Work 创建与改派 | 环境默认“跟随 Agent”，可显式选择本 Work 的环境。预览每个目标采用的版本、环境、目录和权限 | 若覆盖影响 Team，展开受影响的成员。明确列出不兼容项，允许改选或暂不启动 |
| Run 详情 | 展示本轮触发、计划与实际配置、会话新建或恢复、事件、交互请求和最终结果 | 区分等待审批、等待回答、正在停止、状态待确认。仅有权限的用户能操作 |

首版继续从 Agent 编辑器选择 Skills、MCP、知识和记忆。资源目录可由部署导入，后续再扩展专用管理页。模型测试和环境检查使用独立的检查记录，不生成正式 Work 或可续用的正式 Session。

<a id="auth"></a>

## 2　谁需要什么凭据

### 2.1　身份与授权

| 链路 | 身份依据 | 允许的操作 |
| --- | --- | --- |
| 浏览器 → Frigate | 已验证的操作者身份与权限 | 管理员维护运行配置。普通用户使用获授权的资源，审批和人工核对另行授权 |
| Go → 本次 Runtime | Go 创建的专属子进程管道，绑定 `run_id` 与 `execution_instance` | 只接受当前实例的事件和请求。身份由启动方确定，模型不能指定调用者 |
| DSH → 模型服务 | 提供方凭据引用，如 `DEEPSEEK_API_KEY` | 只对已绑定的提供方和服务地址生效。参见 [DeepSeek API 鉴权](https://api-docs.deepseek.com/zh-cn/) |
| dsh-remote → SSH 主机 | 插件已管理的机器身份、SSH 配置或凭据 | 访问计划指定的远程工作区。Frigate 保存环境引用与策略，不复制私钥 |
| DSH → MCP | 服务对应的凭据或已有 OAuth 授权 | 限定服务、工具集合与授权主体。需要重新授权时提示管理员 |
| Frigate 工具 → Go | 本次运行专有的调用通道 | 只允许当前 Work、合法子 Work 和本轮角色范围内的动作。禁止调用 Settings |

**当前限制。** [HTTP 入口](../internal/frigate/http.go) 的共享 Basic 认证只校验密码，本机还可匿名访问。用户名不能证明管理员身份。新增页面前先建立服务端身份校验，推荐接入部署方可信身份网关，或给单机部署提供独立管理员登录。网关模式只信任经认证的网关连接，剥离客户端伪造的身份头。匿名与旧共享密码模式默认关闭管理写入、凭据查看、审批和人工核对，保留部署配置下的普通操作。

服务端将权限分成使用资源、管理配置、批准工具调用、核对未知执行。登录后通过 `GET /api/me` 读取权限。隐藏按钮仅用于改善交互。先鉴权，再按工作空间、主体、方法、路径和幂等键查回执。重放前复查可见范围。触发记录保存授权主体，自动唤醒与子任务沿用原授权上限，不能借队长身份扩大资源权限。启动和工具写入时重新检查当前授权。

不同授权主体或权限范围的触发分开排队、分开续聊。独立身份模式下，调试会话记录创建人并逐次验证归属。旧共享密码会话只能视作同一个受限主体，不能提供个人调试隔离。正式执行启用前要配置至少一个有核对权限的独立身份，或提供部署端受审计的核对入口，避免待确认实例永久占用容量。

### 2.2　凭据来源与轮换

优先复用部署方已配置的 DSH 凭据。若采用 DSH 的本地凭据提供方，官方解析顺序为 **已保存凭据 → 启动环境 → 启动目录的 `.env` → DSH home 的 `.env`**。其 `describe`、`set`、`unset` 属于 DSH 插件服务，Frigate 需要实现受限的管理适配。参见 [DSH 本地凭据与访问边界](https://github.com/deepseek-ai/deepseek-harness/blob/master/packages/credentials/credentials-local/README.zh.md)。

| 来源 | Frigate 操作 | 选择规则 |
| --- | --- | --- |
| 运维注入的环境变量或外部凭据服务 | 管理员从部署允许的引用中选择，页面只读 | 禁止用户输入任意系统变量名。实际来源与期望不符时阻止使用，提示存在覆盖 |
| 已有 DSH 存储 | 检查并关联已配置项 | 只在指定的受管 home 中发现允许的名称。保留原来源和所有者，不导入明文 |
| Settings 新增的密钥 | 管理员通过专用写入接口提交，由受控适配器写入批准的存储 | 只允许管理 Frigate 拥有的引用。缺少受控写入或运行隔离时关闭写入，仍可用外部引用 |

**新增与轮换流程**

1. 管理员选定用途和目标，后端校验服务地址与凭据允许范围。更换提供方或地址必须重新授权。限制重定向和出站目的地，防止检查接口把凭据发送给任意地址。
2. 浏览器仅在提交时通过 HTTPS 发送新值。输入框默认留空，提交后清空。响应只返回别名、来源、是否已配置、revision 和检查状态。禁用请求体日志、浏览器持久缓存和自动重试。
3. 专用处理器先登记唯一操作号与期望 revision，再于工作空间事务外写入凭据存储。按引用串行处理，写入后核对实际来源。只提交元数据与审计结果。外部已写而数据库结果未知时标记待核对，按存储方的操作号或版本核实。若只有 `describe` 返回的来源与配置状态，无法据此确认新值已写入，禁止自动重试，由管理员显式重新轮换并检查。
4. 同一凭据引用轮换后无需重新发布 Agent。新请求按提供方实际生效规则解析。已在执行的 Run 可能在下次模型调用读到新值，保留轮换时间线。撤销时立即禁止新派发，提示管理员处理活跃执行。停用引用后禁止尝试低优先级同名密钥。

**存储边界。** PostgreSQL 保存凭据引用、来源、状态和审计元数据。专用密钥请求绕过现有通用 `replay`，禁止把密钥、其请求体摘要或上游原始错误写入工作空间、快照、事件和备份。适配器按字段允许列表投影结果，对文本和错误做脱敏与限长。执行计划、提示词、命令行参数、WebSocket 通知均不携带凭据值。

**运行边界。** DSH 本地文件权限无法隔离同一系统用户执行的工具。使用独立服务身份和受管 home，运行时与工具分别限定可读目录和环境变量。工具不可访问凭据目录、控制通道及后端环境。若部署无法提供这一隔离，使用外部凭据代理并限制工具能力，无法满足策略的配置不派发。禁止把 Frigate 数据库地址、控制台密码或管理员身份传入子进程。具体测试见第 9 节。

<a id="architecture"></a>

## 3　服务端怎样驱动 DSH

```mermaid
flowchart LR
    UI["浏览器"] <-->|"同源 REST / WebSocket"| Go["Frigate Go 服务"]
    Go <--> DB[("PostgreSQL")]
    Go --> Q["调度与计划解析"]
    Q --> A["DSH Adapter"]
    A <-->|"Frigate JSONL v2"| R["每个 Run 一个 TS Runtime"]
    R <-->|"SDK JSON-RPC"| D["DSH 专用 Profile"]
    D --> M["模型、Skills、MCP、记忆"]
    D --> W["dsh-remote 工作区"]
    D --> T["Frigate 工具插件"]
    T <-->|"受限本机通道"| R
    A -->|"校验动作并提交"| Go
```

| 实现位置 | 职责 | 关键约束 |
| --- | --- | --- |
| `internal/frigate/` | 保留 Agent、Work、Team、评论、版本、队列、授权与动作事务。构建本轮输入 | 唤醒、派发、重试和 Work 状态变更统一在这里处理 |
| 拟增 `internal/dsh/` | 进程生命周期、v2 编解码、能力检查、停止、结果归一化。通过现有 `Executor` 的适配实现接入 | 不依赖 Go 业务包。协议类型独立，业务层负责转换，避免循环导入 |
| 拟增 `runtime/` | TypeScript 解析受管资源、调用 SDK、绑定工作区、转发事件、处理交互和关闭进程 | 每次 Run 一组受控进程。SDK 子进程跟随 Runtime 回收。无需浏览器连接 DSH Web |
| 拟增 `runtime/plugins/` | 为受管 Profile 提供角色指令、工具注册与工作区适配 | 工具只看到允许的参数和脱敏结果，配置管理能力与执行工具分离 |
| DSH 与 dsh-remote | 模型循环、工具执行、持久化对话、远程工作区 | Frigate 留存业务事实、运行关联和脱敏日志。恢复会话需要同一持久化存储 |

### 3.1　选择 SDK 的依据与边界

[官方 TypeScript 客户端](https://github.com/deepseek-ai/deepseek-harness/blob/master/packages/sdk/client/README.zh.md)能启动 DSH 子进程、初始化模型和工作目录、恢复会话、接收事件。采用基于 SDK 应用组合的专用 `frigate` Profile，装载受控插件。Profile 名称是拟议的部署配置。上游 [Profile 与组合包](https://github.com/deepseek-ai/deepseek-harness/blob/master/docs/architecture.zh.md)支持按部署组装能力。

Go 与 Runtime 之间保留 Frigate 的业务协议。Runtime 内部使用 [DSH SDK 协议](https://github.com/deepseek-ai/deepseek-harness/blob/master/packages/sdk/protocol/README.zh.md)。两侧各自维护标准输入输出，不能把两套帧混在同一条流内。普通 Work 和评论使用不经过原生斜杠命令路由的 `session/prompt`，避免用户文本意外触发 DSH 控制指令。SDK 事件按根 Session 过滤并关联本轮消息，子 Agent 的结束事件不能结束根 Run。

参考 [Multica 的专用 Runtime](https://github.com/multica-ai/dsh-multica-runtime) 的版本握手、进程控制和事件归一化。其 `--profile multica --stdio` 依赖专用组合包，不能直接读取 Frigate 的 RunInput。无需引入 Multica daemon 或复制整套运行平台。

### 3.2　哪些能力需要部署确认

| 已有依据 | 本次集成需要交付的证据 | 未满足时的行为 |
| --- | --- | --- |
| 已有 dsh-remote 能完成远端操作 | 专用 Profile 在无人值守模式能绑定并核对指定工作区，且不会意外用本机工具操作远端路径 | 保留 v1 入口供已完成接线的部署使用。v2 仅开放已通过的环境 |
| SDK 可恢复持久会话 | 进程退出后以同一 home 和工作区续接，第二轮能回答第一轮随机口令 | 明示不支持续接或恢复失败，允许用户选新会话 |
| SDK 提供审批和用户提问协议 | Runtime 能将请求关联当前 Run 和有效期，传回用户决定 | 未接入应答时拒绝需审批的操作，展示具体原因 |
| 本地适配器能清理进程 | 部署入口对中断、远端在途操作和终态能提供什么证据 | 无法确认时保留待确认，不宣称远端已停止 |

在部署清单中固定 DSH、SDK、Runtime 和插件的兼容版本。检查报告包含实际版本、协议号、支持能力、检测时刻和失败原因。新组合先通过第 9 节对应场景再启用。一次探测只能说明当时能力，不能证明所有目标在线。

<a id="plan"></a>

## 4　从 Agent 配置生成执行计划

### 4.1　何时选择、何时冻结

| 时点 | 动作 | 后续变更的影响 |
| --- | --- | --- |
| 保存草稿 | 保存 `Spec` 的资源引用与参数。按资源类型校验字段，拒绝内嵌密钥、启动命令、任意 Profile 路径或环境变量 | 缺失引用允许以待处理状态留在草稿 |
| 发布或创建调试会话 | 校验必需资源和使用范围，固定明确指定的资源版本。调试固定草稿 revision，关闭正式记忆和平台写能力 | 发布不发起外部连接。草稿变更仅影响新调试会话 |
| 触发预览 | 展示环境来源、有效模型、成员版本、目录、读写权限和阻塞原因，预览标识覆盖资源 revision | 提交时重新计算，实际目标、版本或权限变化返回冲突，要求刷新 |
| 首次派发 | 在绑定事务内按 Agent 冻结默认值和解析后的非秘密资源版本。Team 同时固定队长和成员。保存有序触发明细，入队 | 修改系统默认值不会把旧任务无提示转移到另一台机器 |
| 调度领取 | 原子检查并发和工作区冲突，分配执行实例，冻结本轮 Work、评论、结果摘要和执行计划 | 启动后的新增评论进入后续 Run，运行中计划保持不变 |
| 启动前及恢复后 | 在事务外解析实际资源、复核当前权限、凭据来源和实际工作区。写入脱敏执行证据 | 目标漂移、授权撤销或固定版本不可用时拒绝发送任务。凭据值按授权引用获取 |

**资源映射。** `model.ref` 指向模型条目，解析出提供方、模型 ID 和受支持的参数。Skills 固定版本。MCP 限定服务与工具子集。知识和记忆记录来源、命名空间与读写策略，动态来源的实际内容可能随时间变化。Profile 只可从受管列表选择。DSH 默认加载的额外工具也要纳入策略检查。无法落实指定限制时，在执行前返回 `capability_unavailable`。

### 4.2　执行环境与并发

1. **选择目标。** 本 Work 显式指定的环境优先，其次为 Agent 默认环境，最后为系统默认环境。每一级只有在未指定时才进入下一级。已指定但不可用、无权限或不兼容时禁止回退。目录按 Work 显式目录、同一目标下的 Agent 默认目录、环境默认目录选择。换目标时不沿用旧主机路径。
2. **固定范围。** Work 显式覆盖对本 Work 的各个参与者生效，逐个校验。已知 Team 成员不兼容时在预览列出，要求调整覆盖或暂不启动。单独邀请的目标不可用时保留评论并返回目标级失败。子 Work 默认继承父级显式覆盖，父级未指定时按子任务执行者自己的默认环境解析。子 Work 独立改派可显式重选。首次派发后的环境切换需要新绑定和明确预览，既有 Run 与旧线程保留原绑定。
3. **验证工作区。** 解析稳定的机器标识和目标端规范路径，限制在授权根目录内，检查符号链接解析结果。区分远程目录、宿主映射目录和 DSH 的有效工作目录。新建与恢复时均在发送消息前核对绑定。若部署采用 [flymysql/dsh-remote](https://github.com/flymysql/dsh-remote/blob/main/docs/reference.zh.md)，其远程上下文与 Session 工作区有关。只有传入目录字符串不足以证明会话已连接指定主机。
4. **并发控制。** 同一会话通道串行。调度同时检查全局、稳定 Agent 身份、环境额度和工作区读写冲突。首版按“机器稳定标识 + 已登记的工作区根”分组，重叠目录及别名归为同一组。只读可并行，写入独占，无法证明只读则按写入处理。调试与正式执行共用限制。待确认 Run 继续占用额度和对应工作区，页面显示等待原因与关联 Run。

### 4.3　本轮任务与历史背景

当前 [Run](../internal/frigate/model.go) 已有线程、触发类型和覆盖评论 ID，但 [makeInput](../internal/frigate/runner.go) 会收集整个 Work 的评论。[评论路由](../internal/frigate/comments.go) 中的 `mention`、`member_reply`、`reply` 等来源在入队时可能统一变为 `comment`。v2 在路由时保存 `triggers[]`，按时间和稳定 ID 排序。保留首次分配、每条新增请求、来源 Run、评论 ID 与 revision，合并不能覆盖首条意图。

模型每次接收三个层次的输入。第一层是平台规则、版本化 Agent 指令和团队角色。第二层是当前目标、验收标准、已完成操作与必要的背景摘要。第三层是本轮要处理的新增请求。首次启动提供完整任务说明，续聊只追加新增内容和发生变化的背景。仅备注、删除内容、无关线程不作为新增指令。历史材料超过输入预算时先压缩背景，保留明确要求和产物引用。

以下为拟议 `ExecutionPlan` 的节选，示例 ID 已缩写。Go 单独保留授权和私有资源映射，向 Runtime 发送最小可执行投影。

```json
{
  "schema_version": 2,
  "run_id": "r-103",
  "execution_instance": "x-103",
  "purpose": "work",
  "agent": {"id": "lead", "version_id": "lead-v3", "leader": true},
  "binding_id": "b-42",
  "thread_id": "thread-1",
  "runtime": {"profile": "frigate", "model": {"ref": "default-chat", "version": "4"}},
  "environment": {"ref": "dev-01", "revision": 2, "directory": "/srv/app", "access": "read"},
  "session": {"mode": "resume", "id": "s-lead-42"},
  "task": {
    "work_id": "w-42",
    "goal": "核对本次发布是否满足验收条件",
    "triggers": [
      {"type": "comment", "source": "member_reply", "comment_id": "c-8", "revision": 1, "source_run_id": "r-102", "content": "回归测试已通过，报告见附件。"}
    ],
    "artifact_ids": ["a-7"]
  }
}
```

### 4.4　Session 生命周期

| 情形 | 行为 |
| --- | --- |
| 正式续聊、队长再次被唤醒 | 按工作空间、授权主体及权限范围、Work、绑定、Agent、AgentVersion、线程与环境指纹匹配，复用最后一个确认成功且未失效的根 Session |
| 调试 | 独立的 DebugSession、草稿快照、会话存储范围和关闭的正式记忆。清除时先停止活跃 Run，清理 Frigate 记录与受管 DSH 会话，外部清理失败可追踪 |
| 新 Work、切换环境、独立改派、明确重新运行 Work | 新建会话并记录原因。旧线程按原绑定继续。禁止将旧会话交给另一个 Agent |
| 续接失败 | 区分找不到、被占用、存储错误和不兼容。确认尚未提交新输入时可以提示新建会话。禁止静默改为空白会话或重复提交 |
| 手工重试历史 Run | 使用原版本、任务快照与环境版本，重新授权，默认新会话。附上已经成功的动作摘要，避免接入已经向前推进的历史会话。原 Run 在排队时取消且无输入快照时，明确标注按保留的触发重新组装 |

环境指纹由受管 home 标识、Profile 兼容版本、提供方和模型、工作区标识、有效目录、权限范围及影响上下文的资源版本生成。禁止纳入密钥值。单纯密钥轮换不改变指纹，授权主体或访问范围变化要重新评估。恢复对话不会恢复外部 shell 或未完成的远程进程，参见 [SDK 会话恢复约定](https://github.com/deepseek-ai/deepseek-harness/blob/master/packages/sdk/client/README.zh.md)。

<a id="protocol"></a>

## 5　Go 与 Runtime 的双向协议

### 5.1　接线与状态推进

v1 继续由 `FRIGATE_DSH_LAUNCHER` 和 `FRIGATE_DSH_ARGS` 指定，首行接收裸 `RunInput`。建议为 v2 单独增加 `FRIGATE_DSH_V2_LAUNCHER` 和 `FRIGATE_DSH_V2_ARGS`。部署端为各入口分配版本化的 `launcher_ref`，通过允许名单选择 v2，未配置时默认 v1。仅在 v2 模式等待握手。入口缺失或版本不匹配在提交任务前失败，禁止通过启动一次任务再切换协议重试来探测版本。

```mermaid
sequenceDiagram
    participant G as Frigate Go
    participant R as TS Runtime
    participant D as DSH
    G->>G: 领取 Run，冻结计划，状态 dispatched
    G->>R: 启动子进程
    R-->>G: ready，版本与能力
    G->>R: execute，执行实例和计划
    R->>D: 初始化，创建或恢复会话
    R->>R: 校验实际模型、权限与工作区
    R-->>G: session，实际会话和环境摘要
    R->>D: session/prompt，提交本轮消息
    D-->>R: 持久入队回执与运行事件
    R-->>G: accepted，随后 started
    G->>G: 收到 started 后标记 running
    D-->>R: 输出、工具调用或交互请求
    R-->>G: text / tool / action / interaction
    G-->>R: action_result / interaction_result
    R-->>D: 工具结果或用户决定
    D-->>R: 根会话结果和受管活动结束证据
    R-->>G: completed / failed / cancelled
    G->>G: 保存终态，释放占用并通知页面
```

帧采用 UTF-8 JSONL，每行一个 JSON 对象。stdout 只承载协议，诊断必须脱敏。沿用现有单帧 1 MiB 上限，大文本主动分块，文件走产物引用。所有写入排入单一发送队列，避免 `cancel` 与动作回执交错。等候工具或审批期间仍需读取控制帧。

| 方向 | 类型 | 语义 |
| --- | --- | --- |
| Runtime → Go | `ready` | 唯一的进程级握手帧，携带 `v`、Runtime 版本、支持能力。只表示适配程序已就绪 |
| Go → Runtime | `execute` | `v`、`run_id`、`execution_instance` 和 `plan`。每进程只接受一次，重复或冲突拒绝 |
| Runtime → Go | `session` | 会话 ID、是否恢复、有效模型和工作区摘要。与计划冲突时 Runtime 在提交任务前退出并报告原因 |
| Runtime → Go | `accepted`、`started` | 前者记录 DSH 持久入队的消息 ID，仍显示启动中。后者报告本轮实际开始，推进至 running。运行事件早于入队响应时先按实例缓冲 |
| Runtime → Go | `text`、`tool`、`diagnostic`、`usage` | 输出增量，工具调用 ID、名称、阶段、耗时、结果摘要，诊断和可选用量。工具观察事件不得触发平台写入 |
| Runtime ↔ Go | `action` / `action_result` | 工具请求和事务回执。v2 每次写操作必须提供请求 ID 和幂等键 |
| Runtime ↔ Go | `interaction` / `interaction_result` | 工具审批或用户提问，以交互 ID、实例和截止时间关联 |
| Go → Runtime | `cancel` | 停止本次执行，附原因和关联请求 ID。接收请求不等同于确认停止 |
| Runtime → Go | `completed`、`failed`、`cancelled` | 互斥的已确认终态，含最终会话 ID、结果摘要或错误码和证据。发出后关闭本次进程 |
| Runtime → Go | `observation` | 以 `state=unknown` 说明无法确认的阶段和原因。通信中断时 Go 也能独立生成该观察记录 |

除 `ready` 外所有帧都带协议版本、Run ID 与执行实例。Runtime 发出的运行事件另带实例内递增的 `seq`。Go 按实例和事件序号去重，重复动作另外按幂等键回复原结果。浏览器使用数据库分配的 `sequence`，它可以跳号，不能与协议序号混用。过期实例、终态后的额外帧仅记录诊断。保留已提交的权威终态。

以下示例展示成员发布评论后的双向回执。协议版本、帧名和字段均属于拟议的 Frigate 协议。

```jsonl
{"v":2,"type":"action","run_id":"r-102","execution_instance":"x-102","seq":8,"request_id":"req-6","action":{"type":"comment","idempotency_key":"call-6","comment":{"content":"回归测试已通过，报告见附件。"}}}
{"v":2,"type":"action_result","run_id":"r-102","execution_instance":"x-102","request_id":"req-6","ok":true,"operation_id":"op-6","result":{"comment_id":"c-8","targets":[{"agent_id":"lead","outcome":"enqueued","run_id":"r-103"}]}}
```

### 5.2　停止、异常和恢复

状态沿用 `queued → dispatched → running → completed / failed / cancelled`。启动前可直接失败或取消。停止请求、交互等待、观察状态分别保存，避免扩展 Work 七态。SDK 只确认输入入队时不能宣称模型已读。单个工具完成、某个子 Agent 空闲、收到最后一段文本、进程退出码为零，都不足以独立证明本次执行成功。

| 现场 | 服务端处理 | 用户可见结果 |
| --- | --- | --- |
| 排队取消、尚未下发执行且确认未启动 | 撤销待处理意图，记录取消终态 | 已停止，无远端执行 |
| 解析配置失败、启动文件不存在、握手不兼容 | 确认未提交任务后标记 failed，并注明失败阶段 | 可修改配置或明确重试 |
| 运行中取消或超时 | 记录停止请求，先发 `cancel`，按能力中断本轮并等待。宽限期后清理本地进程组 | 显示正在停止。只有确认本次执行及相关远端活动已停止才显示已停止 |
| 停止与正常结束并发 | 根据同一实例的有效结果提交一次终态，留存停止请求时间 | 已先完成则显示完成，避免把已交付结果改为取消 |
| 已发送任务后丢连接、进程异常退出、丢失终态 | `execution_observation=unknown`，保留实例、通道、容量与工作区占用，撤销交互授权 | 显示待确认，禁止再次派发同一执行 |
| Frigate 重启 | 恢复排队记录。已派发和运行中的实例先标记待确认，有可靠查询能力时按实例核对 | 无法自动核对时使用已有 `POST /api/runs/{id}/resolve`，输入实例、真实结果和依据，记录操作者 |
| 已确认失败或取消后手动重试 | 新建 Run 和实例，保留 `retry_of_run_id`，重查资源权限和已完成的协作操作 | 预览原版本、原目标和可能已产生的外部影响 |

`cancel` 是 Frigate 侧请求，不能假定 SDK 或远端插件存在同名方法。部署适配器需把可用的中断能力、超时和证据映射到协议。执行进程已丢失且没有可用控制入口时，仅记录停止意图并向用户说明无法送达。v2 首版不自动重跑已发送的业务输入。

### 5.3　审批与提问

- **工具审批。** 详情页展示 Agent、Work、工具名、目的、目标和脱敏参数，允许具备权限的人选择“仅允许本次”或“拒绝”。平台授权禁止的动作直接拒绝，审批不得升级既有权限。
- **用户提问。** 展示问题、可选项和输入框，回答按原始问题 ID 回送当前实例，不新增触发评论。需要长期等待时，Agent 可回报缺项并将有权修改的 Work 置为 blocked，然后结束本轮。
- **时限与并发。** 等待期间保留会话和执行槽位，显示截止时间。仅第一个有效决定生效。断开浏览器后可重新读取未决项。超时、停止或执行通道断开时关闭请求，未确认操作不放行，迟到回答返回冲突。没有应答能力时不展示可操作按钮。
- **协议映射。** 参考 [DSH SDK 的审批、提问与会话事件](https://github.com/deepseek-ai/deepseek-harness/blob/master/packages/sdk/protocol/README.zh.md)。审批和用户回答属于当前运行交互，均不代表批准 Work 验收。

<a id="collaboration"></a>

## 6　让 DSH 通过工具参与 Team 协作

首选在专用 Profile 内注册 Frigate 工具插件。插件通过每次运行私有的本机 IPC 与 Runtime 通信，Runtime 转成 `action` 帧。将 IPC 端点与按实例签发的短期调用凭证只交给受信任插件，结束时撤销。禁止把凭证写进 Prompt、命令行、普通工具环境或持久化会话。Go 根据当前管道与数据库中的 Run 反查权限，忽略模型自报的身份与角色。

| 工具 | 动作 | 允许的范围 |
| --- | --- | --- |
| `frigate_get_work`、`frigate_list_comments`、`frigate_get_team` | 新增受限读取 | 当前任务、允许的子任务摘要、可见讨论及绑定的 Team 快照。区分实时读取与启动快照 |
| `frigate_comment` | `comment` | 当前 Work 的进展或结果。仅队长可在允许范围内精确提及快照成员并触发委派 |
| `frigate_create_child_work` | `create_child` | 当前负责团队的队长创建交给成员的子 Work。复用分配、版本与环境校验 |
| `frigate_update_work` | `update_work` | 仅当前归属允许的状态与字段。旧负责人不能覆盖新负责人。done 由人类确认 |
| `frigate_add_artifact` | `artifact` | 当前 Run 登记报告、文件或链接，校验关联评论和可见范围 |
| `frigate_team_activity` | `team_activity` | 队长记录 action、no_action 或 failed 及简短理由 |

**写入规则。** 复用 [applyAction](../internal/frigate/actions.go) 和领域服务。先检查实例、运行状态、用途、权限、绑定和取消范围，再提交业务变化、触发意图和幂等回执。普通文本、工具日志及模型输出中的 JSON 均不触发操作。调试不注册正式协作工具，Go 仍独立拒绝越权请求。范围取消后的迟到回报最多保留为历史，不能继续派发。

**同一 Run 内的去重。** `request_id` 关联一次问答，稳定的工具调用 ID 生成 `idempotency_key`。服务端在提交写操作的同一事务生成 `operation_id` 并保存回执。响应丢失后同键同内容返回原回执，异内容返回冲突。收到 `ok=true` 还要查看各目标的 `enqueued / coalesced / suppressed / unavailable`。

**跨 Run 的去重。** 重试前从数据库按重试链读取已提交操作与对象 ID，即使原回执没有送达也能找回。重放委派须提供 `replay_of_operation_id`，校验同一重试链、Work、目标、规范化请求内容和当前权限后，返回既有子 Work 或评论。无法判断是否为新委派时要求明确确认。外部工具的副作用无法靠平台回执回滚。

**示例 · FRG-42 发布回归**

| 步骤 | 发生的事 | 应看到的结果 |
| --- | --- | --- |
| 1 | 用户分配给研发 Team，环境选“跟随 Agent” | 仅队长 r-101 启动，绑定队长 v3 和测试员 v2 |
| 2 | 队长在父 Work 精确提及测试员并记录判断，随后本轮结束 | 评论和成员 Run r-102 一次提交。父 Work 仍在进行中 |
| 3 | 测试员在 Test-01 登记报告 a-7，再提交回报 c-8 | 成员独立会话。队长收到一条新的 member_reply，已能读取报告 |
| 4 | 队长 r-103 在 Dev-01 恢复原会话，依据报告提交摘要和 in_review | 用户看到交付，队长自己的评论不会再次唤醒自己 |
| 5 | 用户确认完成或回复要求修改 | 确认后进入 done，回复按原线程和版本继续 |

若改为创建自动派发的子 Work，同一份工作不再通过父评论重复委派。所有未归档子 Work 都进入 done 或 cancelled 后，父负责人只被唤醒一次。子 Work 到达 in_review 或单次 Run 正常结束均不满足此条件。

<a id="api"></a>

## 7　数据与 API 契约

### 7.1　持久化增量

沿用 [PostgreSQL 工作空间事务和独立事件表](../internal/frigate/store.go)。首版领域对象仍随工作空间提交，以下为逻辑结构。对外按角色返回安全字段，避免把整个内部对象直接序列化给浏览器。

| 对象 | 建议字段 | 一致性约束 |
| --- | --- | --- |
| RuntimeSettings | revision、protocol、profile_ref、default_model_ref、default_environment_ref、concurrency、timeout_seconds、capabilities | 可执行文件及硬上限只读。检查结果另带 checked_at 和配置版本 |
| ModelProvider / Model | provider_ref、endpoint_ref、credential_ref、model_id、options_schema、revision、enabled | 模型版本固定提供方和目标地址。授权与停用即时生效 |
| ExecutionEnvironment | ref、revision、kind、workspace_ref、root、default_directory、access、capacity、scope、enabled | 工作区标识由部署端验证，目录归一化后才能参与并发判定 |
| CredentialRef | ref、purpose、source、owner、configured、managed、revision、rotated_at、status | 同一工作空间内引用唯一。值仅在受控凭据存储中，停用状态独立于物理删除 |
| Work / Binding | 可选 environment_ref、directory，各执行者固定的资源版本、授权来源 | 覆盖改变触发预览版本。旧绑定不可变 |
| Run / ExecutionPlan | 现有 Run 字段，加 protocol、launcher_ref、triggers、plan_snapshot、environment_fingerprint、accepted_at、runtime_message_id、实际配置摘要 | 历史快照只读，期望配置与实际证据分别保存。旧记录无证据时显示未知 |
| ExecutionSession | scope、principal_id、permission_scope、agent_id、version_id 或 debug_session_id、thread_id、fingerprint、dsh_session_id、last_run_id、state | 正式与调试分开。同一持久化存储下的同一 DSH Session 最多一个活跃写入者 |
| RunInteraction | id、run_id、instance、kind、safe_payload、expires_at、status、decided_by、decided_at | 按交互 ID 原子更新一次。持久化最少必要的脱敏信息，敏感输入不得作为普通回答采集 |
| ActionReceipt / Audit | 原操作 ID、调用 ID、Run、操作者、目标、结果、调用时间 | 关联重试链与创建对象，凭据变更单独审计。记录变更事实，省略秘密值 |

数据库事务只做本地校验和状态提交。网络检查、SDK 调用和凭据写入均在工作空间锁外执行，回写时比较 revision 或执行实例。当前 `Store.Update` 与 `Append` 分开提交。新增终态提交方法，在同一数据库事务内完成实例校验、Run 更新、占用释放和终态事件追加，提交后再发 WebSocket 刷新通知。待确认只写观察事件。前端重连后读取 Run 快照，再按 `after_sequence` 补齐日志。

### 7.2　浏览器接口

下表路径统一带 `/api` 前缀。除标明复用或扩展的行外均为拟新增接口。沿用 `expected_revision`、`Idempotency-Key`、游标分页和 `code / message / details / request_id` 错误格式。设置写入必须验证管理员身份。浏览器不会调用 DSH 内部 RPC。

| 方法与路径 | 行为 |
| --- | --- |
| `GET /me` | 当前身份、权限和可见入口。没有明确授权时默认关闭特权操作 |
| `GET /settings/runtime`、`PUT /settings/runtime` | 读取有效配置与部署上限，按 revision 更新默认值和运行限制 |
| `POST /settings/runtime/check` | 仅读取安装、版本、Profile 和插件能力，返回检查 ID |
| `GET /settings/providers`、`POST /settings/providers`、`PUT /settings/providers/{id}` | 管理提供方、受信地址和凭据引用 |
| `GET /settings/models`、`POST /settings/models`、`PUT /settings/models/{id}` | 管理已登记模型和受支持选项。停用保留历史 |
| `POST /settings/models/{id}/check` | 明确触发有界的连接测试，记录模型、配置 revision、时间和脱敏错误 |
| `GET /settings/environments`、`POST /settings/environments`、`PUT /settings/environments/{id}` | 关联受管工作区，设置目录、权限、并发和适用范围 |
| `POST /settings/environments/{id}/check`、`GET /settings/checks/{id}` | 触发只读工作区核对或查询检查记录。状态为待检查、进行中、通过、失败或已过期 |
| `GET /settings/credentials`、`POST /settings/credentials` | 查询安全元数据，创建或绑定引用。创建元数据时不携带密钥 |
| `PUT /settings/credentials/{id}/secret` | 专用新增或轮换接口，只接受操作号、期望 revision 和新值。外部只读来源拒绝写入 |
| `GET /settings/credentials/{id}/operations/{op}` | 管理员按操作号核对写入状态。仅返回时间、状态、可验证的版本与处理建议 |
| `POST /settings/credentials/{id}/disable`、`DELETE /settings/credentials/{id}` | 停用或删除无引用的受管项。外部来源仅解除绑定，不删除外部值 |
| `GET /agent-resources` | 扩展现有目录，按授权返回 kind、ref、显示名、版本、状态和参数 schema。保留 `kind=execution` |
| `POST /works/preview-trigger`、`POST /works`、`PUT /works/{id}` | 扩展环境选择、目标级可用性与版本冲突检查。评论预览、提交走同一套解析逻辑 |
| `GET /runs/{id}`、`GET /runs/{id}/events` | 扩展实际环境、触发明细、当前交互与观察状态。按权限裁剪输入与执行证据 |
| `GET /runs/{id}/interactions`、`POST /runs/{id}/interactions/{iid}/answer` | 读取可见请求、提交一次决定或回答，校验实例、有效期和权限 |
| `POST /runs/{id}/cancel`、`POST /runs/{id}/rerun`、`POST /runs/{id}/resolve` | 复用现有入口，补齐重试预览、实例检查、人工核对授权和审计 |

配置检查异步返回 HTTP 202 和 `check_id`。限定执行时间、频率和操作者范围，结果携带当时的配置版本。不得使用检查接口执行自定义命令或提交任意用户 Prompt。

**普通用户收到的模型选项示例**

```json
{
  "items": [
    {
      "kind": "model",
      "ref": "default-chat",
      "name": "团队默认模型",
      "version": "4",
      "status": "available",
      "options_schema": {
        "reasoning_effort": {"type": "string", "enum": ["medium", "high"]}
      }
    }
  ]
}
```

选项值仅作示例，界面按当前模型能力生成。服务端拒绝未登记字段，防止自由 JSON 参数绕过端点、凭据和工具范围限制。

| 典型情况 | 接口或运行错误 | 建议界面动作 |
| --- | --- | --- |
| 无权配置或使用 | HTTP 403，`forbidden` | 提示联系管理员，隐藏具体凭据和主机信息 |
| 配置或授权已变更 | HTTP 409，`revision_conflict` 或 `preview_stale` | 重新加载并展示变更，不自动换目标 |
| 旧引用丢失、能力不足 | HTTP 422 或启动前失败，`resource_unresolved`、`capability_unavailable` | 定位到资源或环境，保留草稿 |
| 凭据来源冲突或模型拒绝鉴权 | `credential_source_mismatch`、`provider_auth_failed` | 管理员核对来源、地址与轮换记录。普通用户看到配置不可用 |
| 环境与预期不符 | `workspace_mismatch` | 停止提交任务，展示允许披露的计划与实际差异 |
| 交互已失效 | HTTP 409，`interaction_closed` | 刷新当前请求并禁用重复提交 |
| 结果不明时请求重试 | HTTP 409，`execution_state_unknown` | 跳转执行记录，展示最后证据与人工核对入口 |

<a id="delivery"></a>

## 8　实施顺序与兼容迁移

现有 [启动代码](../cmd/frigate/main.go) 读取部署配置，使用 [CommandExecutor](../internal/frigate/runner.go) 调用外部启动器。[本地执行器](../scripts/test-executor.mjs) 已能演示团队动作。它没有调用真实模型，也不能证明远端已经停止。下列阶段将原 [P5.4](implementation-plan.md) 细化为可独立验证的交付项。

| 阶段 | 交付内容 | 进入下一步的依据 |
| --- | --- | --- |
| D1　最小执行链路 | 仅限受控调试。接入 TS Runtime、SDK、版本握手、受限本地环境与 v2 事件，使用部署已有凭据。记录 Profile 对工具、审批、远程和中断的实际支持 | 从浏览器发出草稿请求并看到真实模型结果。无启动回执不显示运行中。v1 测试执行器保持可用 |
| D2　全局设置和鉴权 | 独立管理员身份、四个 Settings 页面、授权目录、凭据来源与轮换、模型测试、资源映射和执行计划 | 管理员完成初始化，普通用户选择资源。调试可证明 Prompt、模型、Skills、MCP 实际生效 |
| D3　会话与调试 | 持久会话映射、环境指纹、本轮触发明细、调试隔离与清理 | 进程重启后两轮对话保留上下文。换版本、换用户授权范围或重建测试不会串用历史 |
| D4　远程执行 | 受管工作区绑定、预览、目录限制、环境覆盖、冲突调度、远端停止证据 | 在授权测试目标执行一次可辨认的任务，证明实际工作区正确，覆盖停止成功与未确认分支 |
| D5　平台工具 | 插件与私有通道、Go 授权、动作回执、产物和操作去重 | 真实 Agent 可回报结果。重复消息与丢回执只产生一次业务写入 |
| D6　Team 协作 | 队长再唤醒、成员版本冻结、子 Work 收敛、历史重试 | 真实模型跑通第 6 节示例，人工确认完成，日志可核对 |
| D7　故障处理与上线 | 审批和问答界面、断线恢复、核对、监控、保留期和回退演练 | 第 9 节通过。每项外部证据记录版本、目标别名、Run ID、结果与未覆盖项 |

**迁移与回退**

1. 先上线可同时读取旧记录与新字段的服务版本。保留 `FRIGATE_RESOURCES` 作为只读导入来源，按 kind、ref 和 version 建立映射，兼容旧的 skill / skills 命名。同名冲突需要明确选择，不能覆盖已管理的条目。
2. 旧版本与 Run 历史原样保留。无法解析的自由输入、旧目录或参数标记为待映射。可用同义引用映射恢复兼容。若实际含义变化则复制为草稿并发布新版本，显式新建绑定。
3. 每个 Run 入队时固定协议和启动器引用，旧记录按 v1 处理。历史重试沿用原协议与可核对的入口，入口缺失则提示不可执行。按允许名单依次放开调试、单 Agent、受控 Team 范围。切换协议时新建会话，禁止把旧执行器的演示 Session 当成 DSH 会话。
4. 回退时先停止接收新的 v2 派发，保留进行中实例的控制与回执处理。排队的 v2 Run 等待恢复或明确取消，待确认项继续占用。仅将后续兼容任务指向可用的旧入口，禁止把已发送任务交给 v1 再执行。
5. 上线观察启动耗时、恢复成功率、工作区冲突等待、动作去重、审批等待和待确认数量。日志清理与 DebugSession 清理各自配置保留期，保留必要的版本、状态和审计事实。

<a id="acceptance"></a>

## 9　验收清单

每项以可回查的 Run、检查记录或自动化测试为证。测试使用专用凭据与受控工作区。下表定义验收目标，[实际结果](dsh-acceptance.md)区分模拟模型、本机真实 SDK、PostgreSQL 和部署验收。

| 编号 | 场景 | 通过条件 |
| --- | --- | --- |
| DS-01 | 空配置启动与已有配置接管 | 未配置时能保存草稿，已有有效凭据时跳过密钥输入。运行检查不产生模型费用或远端操作 |
| DS-02 | 共享密码用户、匿名用户、管理员分别调用接口 | 未授权者不能读取管理元数据、修改配置、审批或核对。伪造用户名与重复幂等键不能绕过权限 |
| DS-03 | 保存、测试和轮换测试密钥 | 从页面响应、数据库、快照、幂等回执、日志与进程参数检索测试标记均无明文。普通工具无法读取凭据存储和后端环境 |
| DS-04 | 同名环境变量与 DSH 存储同时存在，随后停用 | 页面能说明实际来源。来源冲突阻止误用。停用后不回退到其他同名秘密 |
| DS-05 | 两个 Agent 共用模型，轮换凭据，再变更服务地址 | 密钥轮换不改变发布版本。更换地址需要重新授权，已有凭据不自动发送到新地址 |
| DS-06 | 用真实模型完成两轮独立进程调试 | 第一轮记住随机口令，第二轮仅询问口令，检查没有重发第一轮文本。新建测试后无法从原会话读取，正式平台写入与正式长期记忆均被禁用 |
| DS-07 | 在预览后修改资源、并发发布成员新版本 | 提交能发现预览变化。原绑定与排队 Run 保留原版本，新工作采用新版本 |
| DS-08 | 两台目标使用相同路径，另有别名指向同一工作区 | 各自读到对应目标的测试标记。同一可写根串行，不同工作区在限额内并发。越界与错误绑定在任务提交前拒绝 |
| DS-09 | 两个线程各有新评论，其中一个还合并了多次请求 | 每个 Agent 只收到本通道的新要求，顺序与 revision 正确，历史委派不会重复执行 |
| DS-10 | 写动作提交后丢回执，确认原 Run 已失败或取消后手工重试 | 同一动作返回原对象。已成功的子 Work 和成员委派不重复产生，旧负责人无法覆盖现负责人 |
| DS-11 | 团队提及与子 Work 两条路径 | 真实目标产生报告，成员回报能唤醒队长。子 Work 全部关闭后只唤醒一次。Run 完成不会自动验收 Work |
| DS-12 | 取消、超时、进程异常退出与服务重启 | 已证实停止的实例进入 cancelled。未获证据的实例保持 unknown，无重复启动或提前释放。核对后只生成一条终态 |
| DS-13 | 浏览器断线、重复审批、回答过期 | 重连能补齐日志和未决请求，重复或迟到授权无效，停止后工具不能继续获得批准 |
| DS-14 | 用旧启动器、新协议和错误版本依次执行 | v1 首行仍为裸 RunInput。v2 错误版本在执行前拒绝。已发送输入绝不跨协议自动重试 |
| DS-15 | 两位权限不同的用户向同一线程发消息，使用相同请求键，再互查调试会话 | 请求独立入队，互不复用回执与对话，无法读取或操作对方的调试记录 |
| DS-16 | 外部凭据写入后数据库暂不可用，随后核对结果 | 可按操作号查看状态。只有“已配置”时保持待核对，不自动重写，管理员可明确完成新轮换 |

**首批评审建议**　先以 D1–D3 交付“管理员设置模型 → 用户选择资源 → 真实两轮调试 → 发布版本”。随后在 D4 验收具体安装版本的工作区绑定与停止语义。D5–D7 完成真实团队协作、交互和故障演练后，再将 v2 设为常规执行入口。
