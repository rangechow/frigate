# Frigate 的 DSH 设置与鉴权运维指南

如需在同一工作台使用两种执行引擎，请同时阅读 [Codex CLI 接入指南](codex.md)。启用后 Settings 的「DSH Runtime」标签显示为「运行时」，可以分别检查两种引擎。仅使用 [ChatGPT 订阅](codex.md#使用-chatgpt-订阅)时，跳过下文的 DeepSeek 密钥检查和第 3 节的凭据、提供方设置。

本文对应 [设置服务](../internal/frigate/settings.go)、[鉴权](../internal/frigate/auth.go)、[凭据存储](../internal/frigate/credentials.go)和 [Runtime](../runtime/src/run.ts)。产品目标和验收场景见[集成方案](dsh-integration.md)。已有 v1 部署可继续使用[原启动器](dsh-launcher.md)。

## 1　从空配置启动

已按[安装指南](installation.md)部署的用户可以直接配置安装目录下的 `etc/frigate.env`，用 `bin/frigate start` 启动，再阅读第 2 节。安装入口自动指定静态文件目录、Node 和 Runtime 路径。下面的手动构建步骤供从源码目录直接运行的用户使用。

Frigate 后端在服务器本地启动 Runtime，浏览器仅访问 Frigate。准备 Go 1.22 及以上版本、Node.js 24.9 及以上版本、专用 PostgreSQL 数据库。下列示例从项目根目录执行，假设已由部署环境注入数据库连接、独立管理员密码和 DeepSeek 模型密钥。若使用第 3 节的其他凭据来源，可以省略模型密钥检查。禁止将真实密钥写进仓库或启动参数。

```sh
npm --prefix web ci
npm --prefix web run build
npm --prefix runtime ci
npm --prefix runtime run build

: "${FRIGATE_DATABASE_URL:?请由部署环境注入专用数据库连接}"
: "${FRIGATE_ADMIN_PASSWORD:?请设置独立管理员密码}"
: "${DEEPSEEK_API_KEY:?请由部署环境注入模型密钥}"
umask 077
export FRIGATE_ADDR=127.0.0.1:8080
export FRIGATE_DSH_HOME="$HOME/.local/share/frigate/dsh"
export FRIGATE_DSH_ROOTS="$HOME/frigate-workspace"
mkdir -p "$FRIGATE_DSH_HOME" "$FRIGATE_DSH_ROOTS"

export FRIGATE_DSH_V2_LAUNCHER="$(command -v node)"
export FRIGATE_DSH_V2_ARGS="$(node -p 'JSON.stringify([require("node:path").resolve("runtime/dist/index.js")])')"
export FRIGATE_DSH_V2_ALLOW=debug
go run ./cmd/frigate
```

示例使用独立的 DSH home 和工作目录。服务账户需要读写这些目录，home 须为私有目录。不要将个人 Desktop 的整个配置目录、凭据目录、Frigate 源码或服务配置所在目录授权给普通 Agent。只做本地演示时，可在回环监听下用 `FRIGATE_MEMORY=1` 替换数据库变量，退出后业务数据清空，已写入磁盘的 DSH 文件或加密凭据仍在。

首次建议只开放调试。后续可以将 `FRIGATE_DSH_V2_ALLOW` 改为逗号分隔的 `debug,agent:<ID>,team:<ID>`，或者加入 `work` 开放正式工作。未设置或空列表表示全部开放。配置变化需要重启服务。启用 v2 后，未在范围内的任务会显示无法执行，不会改用 v1。

## 2　登录和权限

在[本机工作台](http://127.0.0.1:8080)完成首次初始化。独立管理员密码 `FRIGATE_ADMIN_PASSWORD` 用于验证部署者，随后设置个人管理员用户名和密码。已接入可信网关时可确认当前网关管理员。已有业务数据沿用旧登录规则，管理员确认迁移后才切换。请先备份数据库并检查所有准备给访客展示的内容，详见[人员与权限](people-permissions.md)。

- **开放模式**允许每个进入工作台的人按管理员权限操作，包括执行真实工具、管理模型与凭据。默认仅在全新、本机回环、没有入口密码、独立管理员、TLS 代理或网关配置时开启。首次开启权限管理所需的一次性初始化码存放在服务所在机器的私有临时文件中，路径见启动终端。请让工具与该文件、进程和控制面隔离。
- **权限管理模式**下匿名访客和查看者具有相同的只读业务权限。开发者可以管理业务资源和自动化，管理员负责系统设置、审批、核对和人员管理。个人调试仅本人可见，开发者的私有调试遇工具审批会拒绝该调用，需要审批时请改用正式 Work。
- `FRIGATE_PASSWORD` 是入口共享 Basic 口令，非回环监听必须配置，和独立管理员密码必须不同。开启权限管理后，知道共享口令只代表可以进入工作台，不会取得个人账号权限。
- 初始化、个人登录、人员变更和密钥写入仅接受 HTTPS 或直接回环访问。反向代理部署时在入口终止 TLS，设置 `FRIGATE_TLS_PROXY=1`，代理经回环连接后端并覆盖 `X-Forwarded-Proto: https`，保留前端 Host。禁止外部直接访问后端。关闭敏感路径的请求体日志、代理缓存和自动重试。个人登录会话采用 HttpOnly、SameSite=Strict，HTTPS 下另设 Secure，8 小时有效，退出或重启失效。
- 如使用身份网关，代理需先验证用户，清除同名入站头，再为 API 和 WebSocket 请求写入 `X-Frigate-User` 和 `X-Frigate-Gateway-Token`。配置至少 32 字节的独立随机值 `FRIGATE_GATEWAY_TOKEN` 和 `FRIGATE_GATEWAY_USERS`。令牌不交给浏览器。入口 Basic 仍须同时满足。若要求所有访问都具有个人身份，在网关拒绝未登录请求。

网关配置示例

```json
{"operator":"admin","builder":"developer","observer":"viewer"}
```

首次启用会列出角色映射供部署者确认。旧配置中的 `user`、`approver` 和 `resolver` 默认建议迁移为开发者。启用后，网关名单限定可接入的身份，角色和停用状态以人员页为准。修改网关环境变量后需重启。仅从网关撤销用户名不会抹除历史记录。网关验证优先于个人登录会话，请保留至少一个可用的管理员入口。

`GET /api/me` 返回当前模式、身份、授权版本和可用操作。浏览器发送写请求时用 `X-Frigate-Authorization-Version` 携带当前 `auth_version`，身份发生变化后需重新读取。管理登录信息不传给 DSH。

## 3　配置模型与凭据

在 Settings → DSH Runtime 中检查运行时，随后依次添加凭据、提供方、模型和工作区。每项可用性独立判断。版本握手成功不能证明某个密钥有效或远端环境可访问。

### 3.1　选择一种模型凭据来源

| 来源 | 如何配置 | 更新方式 |
| --- | --- | --- |
| 部署环境 | 默认仅发现非空的 `DEEPSEEK_API_KEY`。可设 `FRIGATE_CREDENTIAL_ENVS` 为允许的变量名列表。只显示可用变量名称，禁止导入 `FRIGATE_` 前缀的内部变量 | 在部署环境更新后重启服务 |
| DSH 存储 | 使用已经准备好的受管 home。通过 `FRIGATE_DSH_CREDENTIALS` 显式声明可以绑定的名称，支持 `DEEPSEEK_API_KEY` 和 `FRIGATE_MODEL_API_KEY`。默认无此类绑定 | 在原 DSH 存储中管理。页面可见仅代表部署已声明，实际来源由 Runtime 在检查和执行时核对 |
| Frigate 管理 | 同时配置 `FRIGATE_CREDENTIAL_DIR` 与 `FRIGATE_CREDENTIAL_KEY`，并完成下述隔离要求。先创建别名，再从独立表单提交新值 | 管理员在 Credentials 里轮换。已启动进程可能继续持有原值，按需停止后重新派发 |

`FRIGATE_CREDENTIAL_DIR` 必须是工作根范围外的私有绝对目录，建议权限 0700。`FRIGATE_CREDENTIAL_KEY` 为 32 字节随机数的标准 Base64 编码。使用部署方秘密管理服务生成、保存并单独备份。重启须使用相同密钥和目录。更换存储主密钥前需另行迁移已有密文。不要在每次启动时重新生成主密钥。未提供二者时禁用受管写入，已配置一种而缺另一种会拒绝启动。

PostgreSQL 只保存凭据元数据、操作号、版本和审计结果。每次成功提交生成独立 AES-256-GCM 密文，写入私有文件并将数据库引用切换至新版本。秘密写入绕过通用请求回执，接口不返回原值。备份与恢复应同时覆盖业务数据库、对应代次的密文和 DSH home，主密钥与备份分开保管。

**部署边界。** 文件权限本身无法隔离同一系统用户启动的任意进程。任务工具、MCP 服务和自定义插件具有不同的信任要求。使用专用服务身份，限制具有系统访问权的插件、可执行目录与出站目标。仅允许受信任的 Runtime 和提供方读取所选凭据。不要向不受信任的工具开放宿主文件系统、进程环境、凭据目录或私有控制通道。参见 [DSH 本地凭据访问限制](https://github.com/deepseek-ai/deepseek-harness/blob/master/packages/credentials/credentials-local/README.zh.md)。

### 3.2　地址与模型

1. 默认模型端点为 `https://api.deepseek.com`。使用自建兼容服务时，用 `FRIGATE_MODEL_ENDPOINTS` 明确列出允许的 HTTPS 基础地址，可用逗号分隔。该配置替换默认列表。地址不得含用户名、密码、查询参数或片段。建议在部署侧另行限制出站访问和重定向。
2. 进入 Credentials，创建“模型”用途的凭据，选择来源与授权的服务地址。DeepSeek 官方密钥绑定官方地址。将别名和服务地址绑定到提供方，再填写由实际服务支持的模型 ID。推理强度选项只填写当前模型支持的值。
3. 模型测试使用固定短消息，会产生实际模型调用和可能的费用。若测试失败，先核对凭据来源，再看服务地址和模型 ID。通过后设为全局默认。Agent 可以选择其他已登记模型。
4. 外部来源只能解除绑定。停用后禁止新派发，已有运行需要单独处理。更换提供方地址需要绑定与新地址匹配的凭据。删除前先解除全部提供方引用，包括已停用的提供方。

DSH 本地凭据存储可能优先于环境变量。当选择外部环境或 Frigate 受管密钥时，Runtime 要求有效凭据来源与环境注入相符。发生冲突时主动失败，禁止依靠同名变量静默回退。SSH 和 MCP 的实际连接仍使用 dsh-remote 与 Runtime 资源配置。登记同名的 SSH 或 MCP 凭据不会自动改写插件已有配置。

## 4　执行环境与资源导入

| 部署变量 | 作用 |
| --- | --- |
| `FRIGATE_DSH_ROOTS` | 以逗号分隔的现有绝对目录。默认空。用于限制本地工作区和远程工作区的宿主映射目录。不能授权文件系统根目录 |
| `FRIGATE_DSH_PROFILES` | 允许的专用 Profile 名称，默认 `frigate`。额外 Profile 需预先安装。名称以小写字母开头，最多 48 字符，仅允许小写字母、数字、下划线和短横线，不得使用 `desktop` 和 `web` |
| `FRIGATE_CONCURRENCY` | 部署并发硬上限，默认 4，范围 1 至 100 |
| `FRIGATE_MAX_TIMEOUT` | 部署超时硬上限，默认 86400 秒。初始运行超时为 1800 秒并受此限制 |
| `FRIGATE_RESOURCES` | Go 端只读资源目录文件，收录 kind、ref、name、version，可指定 `scope=admin`。导入兼容 `skills` 与 `skill` |
| `FRIGATE_DSH_RESOURCES` | Runtime 受管映射文件的绝对路径。资源物理位置、远程主机及 MCP 配置仅交给执行端。文件应置于工作区之外 |
| `FRIGATE_DSH_RELEASE` | 部署版本标记。运行时或资源映射原地变更时更新，防止旧任务在未经核对的新环境中启动 |
| `FRIGATE_LOG_RETENTION_DAYS` | 正式执行的事件日志保留天数。默认 0 关闭。只清理已结束记录的事件，保留 Run、结果和操作回执 |
| `FRIGATE_DEBUG_RETENTION_DAYS` | 调试最后一次执行结束后保留的天数。默认 0 关闭。清理时同时移除调试会话、运行记录及关联日志，并提交受管存储清理任务 |

在 Environments 添加本地环境，先选择仅管理员和只读模式。确保根目录与默认目录都存在且在部署允许的范围内。符号链接解析后仍要位于授权范围。变更默认模型和环境会作用于后续绑定，历史任务保持已有选择。Work 显式环境优先，其次是 Agent 默认环境，最后是系统默认环境。没有可用映射时会明确拒绝执行。

远程环境复用已有 dsh-remote 机器和项目。将已登记的镜像目录加入 `FRIGATE_DSH_ROOTS`，在 `FRIGATE_DSH_RESOURCES` 中设置 `remote` 对应映射。下例使用占位主机与目录，实际值必须匹配插件登记的主机、端口、用户、目录和镜像目录。

```json
{
  "remote": {
    "test-host": {
      "host": "test.example.invalid",
      "port": 22,
      "username": "qa",
      "directory": "/srv/project",
      "mirror": "/srv/frigate/dsh/remote-workspaces/registered-mirror",
      "exec": false
    }
  }
}
```

浏览器中的远程工作区引用为 `test-host`，目录填远端目录，宿主映射目录填已有镜像。映射必须属于本次 DSH home。只读环境禁止写操作，远程命令还需要受管目录中显式启用对应能力。先检查绑定，再在受控目标对照已知文件验证实际执行位置。不要把本机同名目录作为远端替代品。

## 5　故障处理与核对

| 检查项 | 判断依据 | 处理 |
| --- | --- | --- |
| Runtime | 组件、协议、Profile 和能力 | 核对工作目录、Node 版本、已编译的入口和受管 home 权限 |
| Models | 该配置版本的固定请求结果 | `credential_source_mismatch` 核实授权地址与同名来源。鉴权失败核实密钥状态。配置变化后重新测试 |
| Environments | 允许范围、目录及远端映射 | `workspace_mismatch` 核对宿主目录、目标和工作区绑定，禁止临时换机器继续 |
| 凭据轮换中断 | 操作号和对应加密代次 | 用 `GET /api/settings/credentials/{ref}/operations/{operation_id}` 核对。可验证该操作的密文才完成引用切换。无法证明时保持待核对，禁止后台自动覆盖 |
| 执行状态待确认 | `GET /api/settings/unknown-runs` 返回 Run ID、实例、时间和观察状态 | 管理员在确认实际终态后向 `POST /api/runs/{id}/resolve` 提交 `execution_instance`、`status` 和 `reason`。跨用户调试记录仅显示核对所需字段 |
| 会话清理失败 | `GET /api/settings/session-cleanup` 展示清理任务 ID、状态、尝试数和下次时间 | 修复原启动器和存储访问问题后，管理员向 `POST /api/settings/session-cleanup/{id}/retry` 提交空对象。仅允许重试已失败任务 |
| 近期配置操作 | `GET /api/settings/audit` | 可查管理员、操作、目标引用、revision 和时间。审计记录不包含密钥值 |

各类检查均异步返回 `check_id`，可用 `GET /api/settings/checks/{id}` 查询。重复检查同一目标会受限。执行状态待确认时保留资源占用，不能将“本地进程已退出”当成远端已结束的依据。清理任务和未知执行分开处理，重试清理不会再派发 Work。

### 5.1　查看运行指标

管理员可读取 `GET /api/settings/metrics`。返回当前工作空间在 `as_of` 时刻的总计及 `by_protocol.v1`、`by_protocol.v2` 分组。旧的无协议记录归入 v1。数据基于现有 Run，删除调试记录后相应数值会变化。接口不返回原始 Run、主机地址、账户、消息内容或会话 ID。

| 指标 | 口径 |
| --- | --- |
| `queued`、`dispatched`、`running`、`unknown`、`completed`、`failed`、`cancelled` | 状态互斥，待核对单独计数。待核对执行仍占用调度容量 |
| `workspace_waiting`、`environment_waiting` | 排队中因工作区冲突、环境额度分别等待的 Run 数。按调度器最后一次记录的主因计数 |
| `stopping`、`overdue`、`timeout_stops` | 有停止请求且仍在占槽、已达到当前超时上限且仍在占槽、历史中明确标记为超时停止的 Run 数。超时本身不能证明已停止 |
| `average_startup_ms`、`startup_samples` | 从领取到确认启动的平均毫秒与有效样本数。无有效时间对时平均值为 null |
| `resume_attempts`、`resume_succeeded` | 已派发且计划续接的次数、从运行时收到续接成功证据的次数。任务最终成败单独统计 |
| `pending_approvals`、`pending_questions` | 仍可应答的审批和提问请求数，排除已过期、停止中或状态不明的运行 |
| `cleanup_pending`、`cleanup_failed` | 工作空间级清理队列中待处理与已失败条数 |

两个保留期选项接受 0 到 36500 的整数。启用后服务启动时检查一次，此后每小时检查。活跃执行与状态不明的执行不清理。正式 DSH 会话文件的保留由部署端管理，移除后旧会话会无法恢复。

## 6　离线回归

```sh
go test -race ./internal/frigate -run '^Test(Settings|Metrics|Access|People)'
```

测试使用临时工作区、临时密钥和模拟检查回调，覆盖鉴权、跨用户隔离、外部来源、模型端点绑定、异步检查、轮换后断库与核对、删除、受限恢复和清理重试。真实模型与远端安装的验收需要另外记录。
