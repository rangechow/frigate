# 在 Frigate 使用 Codex CLI

Frigate 0.6.0 起，内置 v2 Runtime 支持按 Agent 选择 DSH 或 Codex。同一 Team 可以让 Codex 负责人委派任务给 DSH 成员，也可以反向分工。未设置执行引擎的 Agent 沿用 DSH。v1 外部启动器不提供 Codex 选项。

## 启用

1. 先完成[安装](installation.md)或[从源码启动](dsh-settings.md)的 v2 配置。保留 Node.js 启动器、受管 `FRIGATE_DSH_HOME`、工作根目录和 `frigate` Profile 授权。文件、外部 MCP、记忆和远程工具仍使用已锁定的 DSH 组件。
2. 为运行 Frigate 的系统账号单独安装 [Codex CLI](https://developers.openai.com/codex/cli/)，将程序放在工作区之外。以下示例假定该账号可直接运行 `codex`。当前验证版本为 `0.177.1`。该版本将 App Server 标为实验性，普通模式提问依赖 `features.default_mode_request_user_input`。建议部署时固定经过验证的版本。
3. 设置以下变量并重启服务。安装版的 `etc/frigate.env` 只接受字面值，请将命令输出的绝对路径和对应版本填入配置文件。使用 ChatGPT Login 时无需额外设置模型密钥、提供方地址或环境变量名单。

```sh
codex --version
export FRIGATE_CODEX_BIN="$(command -v codex)"
export FRIGATE_CODEX_RELEASE=0.177.1
```

`FRIGATE_CODEX_RELEASE` 是部署方指定的版本标记。原地更换 CLI 时同步更新它，旧绑定会在重新核对时发现变化。升级 Runtime 或共用资源映射时仍按[安装指南](installation.md)维护 `FRIGATE_DSH_RELEASE`。先用 `FRIGATE_DSH_V2_ALLOW=debug` 验证调试，开放正式工作时改为 `debug,work` 并重启。

## 使用 ChatGPT 订阅

从 Frigate 0.7.0 起，拥有 Codex 使用资格的 Plus / Pro 用户可以使用自己的订阅。使用范围和可用模型以登录账号的实际权益为准。

1. 启用[人员与权限管理](people-permissions.md)，以自己的管理员账号登录。开放模式、旧版共享管理员和匿名访问不能使用个人订阅。
2. 进入 **Settings → 模型**，将「检查引擎」切换至 **Codex**，点击「登录 ChatGPT」，在新标签页完成官方授权。回到原页面等待显示账号、套餐和额度。授权链接只在发起页面显示，五分钟内有效，过期或丢失时取消后重新发起。
3. 点击「添加模型」，认证方式选 **ChatGPT Login**，填写名称、唯一引用和订阅可用的模型 ID，保存并测试连接。无需创建提供方、API Key 或系统默认模型。模型检查会发送一条短请求，消耗订阅额度。
4. 在「执行环境」检查目录。在 **Agents** 中选择 **Codex** 和刚才的个人模型，保存后新建调试会话。发布版本后可发起正式 Work，也可在 Team 中与其他 Agent 协作。

**远程部署。** [官方 App Server](https://developers.openai.com/codex/app-server/) 使用 `account/login/start` 的 `chatgpt` 浏览器流程，回调由服务所在机器上的 Codex 接收。直接在该机的浏览器授权最简单。在另一台电脑上操作时，请将授权链接中 `redirect_uri` 指定的本机端口转发到服务器的同一回环端口。例如回调端口为 1455 时，在浏览器所在电脑上执行 `ssh -N -L 127.0.0.1:1455:127.0.0.1:1455 user@server`，替换用户名、主机和实际端口。不要把回调端口开放到公网，也不要把授权或回调链接发给他人。

**账号和额度。** 「刷新账号与额度」通过 `account/read` 和 `account/rateLimits/read` 查询当前身份、套餐及每个用量窗口。页面显示剩余百分比和本地重置时间。额度暂时不可用时可稍后刷新。登录状态与额度分别判断。执行任务、模型检查或授权仍在进行时，请等待结束或取消后再切换账号。

**所有权。** 只有模型所属的个人管理员可以检查和使用该模型。含个人订阅模型的团队由本人发起，保留原有的协作、工具授权和审批。其他用户（含其他管理员）、定时任务和 Webhook 均不能借用额度。个人模型不能设为系统默认模型。正式 Work、评论、交付物仍遵循原有工作台可见性，请不要在任务中写入秘密。需要共享或自动派发时，请另建 API Key 模型。

**持久化。** 保留原 PostgreSQL 数据库和服务账号独享的 `FRIGATE_DSH_HOME`，目录权限为 `0700`，不得将认证目录授权给工作区。每位管理员使用 `frigate-codex-accounts/<身份摘要>` 下的独立 `CODEX_HOME`。[Codex 官方客户端](https://developers.openai.com/codex/auth/)负责在此保存和刷新凭据。Frigate 不读取或复制个人 `auth.json`，不将 OAuth 令牌写入数据库、日志或平台事件。按密钥保护整个目录及其备份。

服务重启后重新登录 Frigate 即可续接，前提是原生授权仍有效。内存演示模式不会保留用户身份。权限模式或角色变化、管理员重置账号后需要重新授权。退出 Frigate 不会退出 ChatGPT，解除绑定请在该卡片点击「退出 ChatGPT」。换用不同 ChatGPT 账号时不能继续原线程，请新建会话或重新分配工作。

## 使用 API Key

已有 API Key 模型沿用原配置。认证方式在创建模型时确定，切换方式请另建模型并更新 Agent。以下示例同时保留 DeepSeek 和 OpenAI 两个端点。已有其他服务时将条目追加到原名单。

```sh
export FRIGATE_MODEL_ENDPOINTS=https://api.deepseek.com,https://api.openai.com/v1
export FRIGATE_CREDENTIAL_ENVS=DEEPSEEK_API_KEY,OPENAI_API_KEY
```

1. 管理员在 **Settings → 运行时** 选择 **Codex**，检查 CLI。检查记录与 DSH 分开显示。运行时检查不调用模型。
2. 在「凭据」添加已授权的环境变量或 [Frigate 管理的密钥](dsh-settings.md)。将提供方绑定到同一 HTTPS 根地址，例如 `https://api.openai.com/v1`。Codex 使用 Responses API，请勿在地址末尾再加 `/responses`。环境变量名必须在 `FRIGATE_CREDENTIAL_ENVS` 中且已设置。
3. 在「模型」选择 **API Key**，填写提供方支持的模型 ID，按需声明推理强度。Codex 接受 `none`、`minimal`、`low`、`medium`、`high` 和 `xhigh` 中已授权的选项。选择 Codex 测试连接。此步骤会发送一条短请求，可能产生费用。
4. 在「执行环境」选择 Codex 检查工作目录。远端沿用[镜像绑定和主机信任配置](../runtime/README.md#远程工作区)，会在实际主机执行只读目录探测。
5. 在 Agent 草稿选择「执行引擎 → Codex」及对应模型，选取[已登记的资源](../runtime/README.md)，保存后新建调试会话。连续发送两条消息，核对会话续接和工具审批，再发布。需要审批时使用管理员调试或正式工作，开发者的个人调试会自动拒绝审批。
6. 新建 Work，或重新分配以创建新绑定。运行记录展示生效的引擎。旧工作重跑仍沿用原绑定。切换引擎时不继承另一引擎的对话历史。

## 配置接口

`POST /api/settings/models` 中的 `auth_mode` 取 `api_key`（默认）或 `chatgpt`。后者只提交名称、引用、模型 ID 和可选的模型参数，省略 `provider_ref`。个人管理员可用 `GET /api/settings/codex/account` 查询状态。发起登录、取消和退出分别使用 `POST /api/settings/codex/login`、`POST /api/settings/codex/cancel` 和 `POST /api/settings/codex/logout`，请求体均为 `{}`。仅发起登录的响应含一次性授权 URL，轮询状态时不会再次返回。

通过 API 提交 Agent 的 `spec` 时，在已有的 `execution` 中设置 `"engine": "codex"`，移除 DSH 专有的 `profile` 覆盖。省略 `engine` 或设置 `"engine": "dsh"` 使用 DSH。`POST /api/settings/runtime/check`、`POST /api/settings/models/{ref}/check` 和 `POST /api/settings/environments/{ref}/check` 可传 `{"engine":"codex"}`，空对象仍检查 DSH。

## 每次运行的边界

- [调度器](../internal/frigate/execution.go)在 v2 握手中检查 Codex 能力，按版本、部署与身份绑定执行。启动器不支持 Codex、程序缺失、版本或权限不符时停止，不自动切换引擎。
- [适配器](../runtime/src/codex.ts)为每个会话建立独立目录，使用 [App Server](https://developers.openai.com/codex/app-server/) 的标准输入输出启动或恢复线程。每个 Run 启动新的进程。正式会话标记保存在受管 home 的 `frigate-work/codex/` 下，调试标记在 `frigate-debug/<debug_session_id>/codex/` 下。ChatGPT 模式由官方客户端在个人认证环境内按线程分开保存会话。删除调试时按标记调用 `thread/delete`，保留其他线程和登录状态。会话历史可能包含工作内容，请保护目录权限。
- Codex 的进程目录是隔离目录。原生本地命令、子 Agent 和图像查看工具关闭。模型通过[私有 MCP 服务](../runtime/src/mcp.ts)使用已登记工作区的文件工具。只读环境不可写，本地写入模式另开放 `write` 和 `edit`。远程命令仅在远端映射显式授权且环境可写时提供。此配置适合受控文件操作，不提供本地终端或直接运行构建脚本。
- Skill 按名称和说明发现，使用 `skill` 读取单文件正文。知识只在新会话发送。外部 MCP 和正式记忆沿用部署映射，外部 MCP 调用及远程命令须逐次审批。工具侧的临时 DSH 会话不接收推理密钥，也不发起模型请求。调试不开放正式记忆和平台协作动作。
- 平台动作共用[同一组参数与权限](../runtime/src/tools.ts)。模型可以在正式工作中读任务、评论、登记交付物，负责人还可以委派子工作。Go 服务按当前实例重新鉴权并记录幂等回执。停止时等待轮次中断确认，执行或外部操作结果不明时进入待确认，核对后再重试。

## 验证

在仓库根目录完成 [README 的构建步骤](../README.md#开发与验证)后运行。测试使用临时目录、本机模拟模型、模拟 MCP 和 SFTP，无需生产凭据或数据库。

```sh
export FRIGATE_CODEX_BIN="$(command -v codex)"
test -x "$FRIGATE_CODEX_BIN" && npm --prefix runtime test
node scripts/verify-local.mjs --codex
node scripts/verify-chatgpt.mjs
```

未提供 `FRIGATE_CODEX_BIN` 时，Runtime 测试会跳过依赖真实 CLI 的用例。混合团队脚本验证三类检查、两轮对话、平台操作、Codex 负责人委派给 DSH 成员、原会话续接、人工验收、取消和调试目录清理。若要检查已有 DSH 部署的兼容性，另运行 `node scripts/verify-local.mjs`。

`verify-chatgpt.mjs` 使用真实 Frigate 和模拟 Codex CLI，覆盖登录、取消、失败脱敏、额度、跨账号拒绝、并发调试、正式任务和退出。准备好**专用可丢弃的空 PostgreSQL 数据库**并将其连接串放入 `FRIGATE_TEST_DATABASE_URL` 后，可运行 `node scripts/verify-chatgpt.mjs --postgres-restart`。该验收会写入测试库，在两次对话之间完整重启服务并核对登录与线程。

单独核对真实 CLI 的授权发起与取消时，可运行 `FRIGATE_TEST_CODEX_BIN="$(command -v codex)" go test ./internal/frigate -run '^TestNativeCodexLoginCancel$' -count=1`。该检查使用临时空环境，仅启动并取消原生 OAuth，不打开授权链接或发送模型请求。真实订阅的额度及自动刷新须在本人授权的环境中核对。
