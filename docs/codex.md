# 在 Frigate 使用 Codex CLI

Frigate 0.6.0 起，内置 v2 Runtime 支持按 Agent 选择 DSH 或 Codex。同一 Team 可以让 Codex 负责人委派任务给 DSH 成员，也可以反向分工。未设置执行引擎的 Agent 沿用 DSH。v1 外部启动器不提供 Codex 选项。

## 启用

1. 先完成[安装](installation.md)或[从源码启动](dsh-settings.md)的 v2 配置。保留 Node.js 启动器、受管 `FRIGATE_DSH_HOME`、工作根目录和 `frigate` Profile 授权。文件、外部 MCP、记忆和远程工具仍使用已锁定的 DSH 组件。
2. 为运行 Frigate 的系统账号单独安装 [Codex CLI](https://developers.openai.com/codex/cli/)，将程序放在工作区之外。以下示例假定该账号可直接运行 `codex`。当前验证版本为 `0.177.1`。该版本将 App Server 标为实验性，普通模式提问依赖 `features.default_mode_request_user_input`。建议部署时固定经过验证的版本。
3. 将下列变量加入服务环境并重启。示例同时保留 DeepSeek 和 OpenAI 的地址。已有其他模型服务时，将对应条目追加到原名单。安装版的 `etc/frigate.env` 只读取字面值，请直接填绝对路径和部署版本，环境变量中的密钥由服务管理器注入。

```sh
codex --version
export FRIGATE_CODEX_BIN="$(command -v codex)"
export FRIGATE_CODEX_RELEASE=0.177.1
export FRIGATE_MODEL_ENDPOINTS=https://api.deepseek.com,https://api.openai.com/v1
export FRIGATE_CREDENTIAL_ENVS=DEEPSEEK_API_KEY,OPENAI_API_KEY
```

`FRIGATE_CODEX_RELEASE` 是部署方指定的版本标记。原地更换 CLI 时同步更新它，旧绑定会在重新核对时发现变化。升级 Runtime 或共用资源映射时仍按[安装指南](installation.md)维护 `FRIGATE_DSH_RELEASE`。只有测试和正式工作均开放时才配置 `FRIGATE_DSH_V2_ALLOW=debug,work`。

## 配置与试用

1. 管理员在 **Settings → 运行时** 选择 **Codex**，检查 CLI。检查记录与 DSH 分开显示。运行时检查不调用模型。
2. 在「凭据」添加模型凭据，选择已授权的环境变量或 [Frigate 管理的密钥](dsh-settings.md)。将提供方绑定到同一 HTTPS 根地址，例如 `https://api.openai.com/v1`。Codex 使用 Responses API，请勿在地址末尾再加 `/responses`。不读取个人 ChatGPT 登录状态或 DSH 模型密钥。环境变量名必须在 `FRIGATE_CREDENTIAL_ENVS` 中且已设置。
3. 在「模型」填写提供方支持的模型 ID，按需声明该模型可用的推理强度。Codex 接受 `none`、`minimal`、`low`、`medium`、`high` 和 `xhigh` 中已授权的选项。选择 Codex 测试连接。此步骤会发送一条短请求，可能产生费用。工作台只能预先识别凭据或端点明显不兼容的模型，需通过测试确认服务支持 Responses API。
4. 在「执行环境」选择 Codex 检查工作目录。远端沿用[镜像绑定和主机信任配置](../runtime/README.md#远程工作区)，会在实际主机执行只读目录探测。
5. 在 Agent 草稿选择「执行引擎 → Codex」及对应模型，选取[已登记的资源](../runtime/README.md)，保存后新建调试会话。连续发送两条消息，核对会话续接和工具审批，再发布。需要审批时使用管理员调试或正式工作，开发者的个人调试会自动拒绝审批。
6. 新建 Work，或重新分配以创建新绑定。运行记录展示生效的引擎。旧工作重跑仍沿用原绑定。切换引擎时不继承另一引擎的对话历史。

通过 API 提交 Agent 的 `spec` 时，在已有的 `execution` 中设置 `"engine": "codex"`，移除 DSH 专有的 `profile` 覆盖。省略 `engine` 或设置 `"engine": "dsh"` 使用 DSH。`POST /api/settings/runtime/check`、`POST /api/settings/models/{ref}/check` 和 `POST /api/settings/environments/{ref}/check` 可传 `{"engine":"codex"}`，空对象仍检查 DSH。

## 每次运行的边界

- [调度器](../internal/frigate/execution.go)在 v2 握手中检查 Codex 能力，按版本、部署与身份绑定执行。启动器不支持 Codex、程序缺失、版本或权限不符时停止，不自动切换引擎。
- [适配器](../runtime/src/codex.ts)为每个会话建立独立目录，使用 [App Server](https://developers.openai.com/codex/app-server/) 的标准输入输出启动或恢复线程。每个 Run 启动新的进程。正式会话保存在受管 home 的 `frigate-work/codex/` 下，调试会话在 `frigate-debug/<debug_session_id>/codex/` 下，随原有调试清理流程删除。会话历史可能包含工作内容，请保护目录权限。
- Codex 的进程目录是隔离目录。原生本地命令、子 Agent 和图像查看工具关闭。模型通过[私有 MCP 服务](../runtime/src/mcp.ts)使用已登记工作区的文件工具。只读环境不可写，本地写入模式另开放 `write` 和 `edit`。远程命令仅在远端映射显式授权且环境可写时提供。此配置适合受控文件操作，不提供本地终端或直接运行构建脚本。
- Skill 按名称和说明发现，使用 `skill` 读取单文件正文。知识只在新会话发送。外部 MCP 和正式记忆沿用部署映射，外部 MCP 调用及远程命令须逐次审批。工具侧的临时 DSH 会话不接收推理密钥，也不发起模型请求。调试不开放正式记忆和平台协作动作。
- 平台动作共用[同一组参数与权限](../runtime/src/tools.ts)。模型可以在正式工作中读任务、评论、登记交付物，负责人还可以委派子工作。Go 服务按当前实例重新鉴权并记录幂等回执。停止时等待轮次中断确认，执行或外部操作结果不明时进入待确认，核对后再重试。

## 验证

在仓库根目录完成 [README 的构建步骤](../README.md#开发与验证)后运行。测试使用临时目录、本机模拟模型、模拟 MCP 和 SFTP，无需生产凭据或数据库。

```sh
export FRIGATE_CODEX_BIN="$(command -v codex)"
test -x "$FRIGATE_CODEX_BIN" && npm --prefix runtime test
node scripts/verify-local.mjs --codex
```

未提供 `FRIGATE_CODEX_BIN` 时，Runtime 测试会跳过依赖真实 CLI 的用例。混合团队脚本验证三类检查、两轮对话、平台操作、Codex 负责人委派给 DSH 成员、原会话续接、人工验收、取消和调试目录清理。若要检查已有 DSH 部署的兼容性，另运行 `node scripts/verify-local.mjs`。
