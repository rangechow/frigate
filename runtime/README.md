# Frigate Runtime

该目录实现 [Frigate JSONL v2](../docs/dsh-integration.md#protocol)。Go 通过标准输入输出控制每个 Run 的 TypeScript Runtime 进程。默认引擎通过官方 [HarnessClient](https://github.com/deepseek-ai/deepseek-harness/tree/master/packages/sdk/client) 启动 DSH。受信任的 [Frigate 工具插件](src/plugin.ts) 在 DSH 内注册工具，经每次启动私有的 Unix 套接字回传平台操作和取消信号。

启用 [Codex CLI](../docs/codex.md) 后，`plan.runtime.engine=codex` 选择 [App Server 适配器](src/codex.ts)。Codex 负责推理，[私有 MCP 服务](src/mcp.ts)转发平台操作，[临时工具会话](src/tool-host.ts)复用 DSH 的文件、MCP 和远程工具。这个工具会话不会收到推理密钥，也不会向模型发起请求。

Go 在派发时按 [Codex 系统设置](../docs/codex.md)确定 `runtime.model.auth_mode` 和 `auth_revision`。定时任务和 Webhook 共用同一条派发路径。使用 [ChatGPT Login](../docs/codex.md#使用-chatgpt-订阅) 时，v2 启动器须声明 `codex_chatgpt` 能力，官方客户端在 Frigate 专用目录管理个人认证。每次执行独立设置 MCP、Skill 和工作目录，按原生线程 ID 续接。调试清理由官方 `thread/delete` 接口删除目标线程。

## 安装与接线

使用 Unix 系统和 Node.js 24.9 或更高版本。本目录的锁文件固定 SDK 和 DSH 为 `0.2.2-rc.5`，固定 `dsh-remote` 为 `1.6.8`。无需全局安装 CLI。请在项目根目录运行以下命令。

```sh
cd runtime
npm ci --ignore-scripts
npm run build
npm test
cd ..
```

将以下配置加入 Frigate 服务的部署环境。每一项使用绝对路径。示例中的 `/srv/frigate` 表示已有的应用目录，数据目录与工作区分开管理。

```sh
export FRIGATE_DSH_HOME=/srv/frigate-data/dsh
export FRIGATE_DSH_V2_LAUNCHER="$(command -v node)"
export FRIGATE_DSH_V2_ARGS='["/srv/frigate/runtime/dist/index.js"]'
export FRIGATE_DSH_ROOTS=/srv/agent-workspaces
export FRIGATE_DSH_PROFILES=frigate
export FRIGATE_DSH_RELEASE=2.0.0
```

部署时先为服务账号建立权限 `0700` 的专用 home 和受限工作目录。避免使用个人 DSH Desktop 的目录。Go 的管理员、凭据服务、数据库和服务地址配置见[主说明](../README.md)。升级包、Profile 或部署侧资源映射时更新 `FRIGATE_DSH_RELEASE`，避免旧计划误用新环境。

- **首次启动**会在受管 home 初始化 `profiles/frigate`，由 `dsh-base` 和 `dsh-sdk-app` 组成。每次执行用独立 overlay 注入受限工具、Agent 指令和模型配置，不改写共享配置。其它获准 Profile 需要部署方预先安装，并支持上述组合与配置项。
- **执行记录**使用 `frigate-work/sessions` 持久化。调试会话在 `frigate-debug/<debug_session_id>` 中独立保存。清理请求仅能删除具有匹配所有者标记的调试目录。检查运行的临时会话结束后清理。
- **模型**对 `https://api.deepseek.com` 使用 DSH 官方提供方。其它获准的 HTTPS 地址通过 DSH pi-ai 的 OpenAI Chat Completions 兼容路由访问，填写完整服务根路径，例如 `https://gateway.example/v1`。推理参数须与实际提供方兼容。
- **鉴权**由 Go 提供单个已选地址对应的凭据。官方路由使用 `DEEPSEEK_API_KEY`，其它路由使用 `FRIGATE_MODEL_API_KEY`。独立 home 中已保存的 DSH 凭据可通过管理员绑定。Runtime 在模型初始化前和会话恢复后通过 `ctx.credentials.describe` 检查实际来源。来源不符时停止执行。保持受管 home、可执行程序与密钥材料在可写工作区以外。
- **检查**在 Settings 内分别进行。Runtime 检查加载 SDK、专用 Profile 和插件，不发送模型请求。模型检查只发一条固定短请求，可能产生费用。环境检查核对有效目录，远端还需要读取目标目录属性。检查结果随实际配置和网络状态变化。

## Skills、知识、MCP 与记忆

Go 的 `FRIGATE_RESOURCES` 是授权目录，只放公开引用、名称、版本和允许的参数。Runtime 的 `FRIGATE_DSH_RESOURCES` 指向服务账号独享的另一份 JSON 文件，保存部署侧物理映射。使用本地模型和普通工作区时可省略该文件。设置前者的示例见下方。

```json
[
  {"kind":"skill","ref":"qa","name":"测试规范","version":"1"},
  {"kind":"knowledge","ref":"manual","name":"产品手册","version":"2"},
  {"kind":"mcp","ref":"tracker","name":"问题跟踪","version":"3"},
  {"kind":"memory","ref":"notes","name":"团队知识","version":"1"}
]
```

相应的 Runtime 映射示例如下。路径、版本、工具名均应替换为实际部署值。

```json
{
  "skills": {
    "qa": {"version":"1","description":"回归测试工作方法","file":"/srv/frigate-data/skills/qa/SKILL.md"}
  },
  "knowledge": {
    "manual": {"version":"2","file":"/srv/frigate-data/docs/manual.md"}
  },
  "mcp": {
    "tracker": {
      "version":"3",
      "tools":["get_issue"],
      "config":{"transport":"streamable-http","url":"https://mcp.example/mcp","headers":{"Authorization":"Bearer ${credential:TRACKER_TOKEN}"}}
    },
    "notes-service": {
      "tools":["search","save"],
      "config":{"transport":"stdio","command":"/srv/frigate-data/bin/notes-mcp","args":[]}
    }
  },
  "memory": {
    "notes": {"version":"1","server":"notes-service","read":["search"],"write":["save"]}
  }
}
```

Skill 按版本注册到 DSH，知识文本仅在新会话中作为参考资料发送。单文件最大 64 KiB。MCP 工具集合受部署端的工具名单约束。记忆服务使用专有的 MCP 条目，必须通过记忆资源访问，调试会话不挂载正式记忆。凭据模板由受管 DSH 存储解析，禁止在配置中写明文。服务管理员需要审核 MCP 命令、插件和目标服务，尤其是同一系统用户运行的本地扩展。

## 远程工作区

运行端使用 [dsh-remote 远端绑定](https://github.com/flymysql/dsh-remote/blob/main/docs/reference.zh.md) 的镜像标识。由部署方在专用 DSH home 内事先配置主机、SSH 身份和已信任的主机密钥，创建已有远程工作区的本地镜像。将该镜像目录单独加入 `FRIGATE_DSH_ROOTS`，不要将整个 home 作为普通工作区。将以下 `remote` 字段并入 Runtime 映射。

```json
{
  "remote": {
    "qa-01": {
      "host": "qa.example",
      "port": 22,
      "username": "qa",
      "directory": "/srv/app",
      "mirror": "/srv/frigate-data/dsh/remote-workspaces/qa.example-qa-22/app",
      "exec": false
    }
  }
}
```

Settings 中选择远程类型，工作区引用填 `qa-01`，宿主目录填 `mirror`，远端根目录和默认目录填 `/srv/app`。实际主机、端口、用户、镜像和远程目录都要与插件解析结果一致。另一个远端目录需要单独登记并绑定相应镜像。Runtime 在发送任务前执行会话内的只读 `rw_stat` 检查。核对失败时停止派发，绝不切换为本地操作。

默认只公开工作区内的远端文件工具。仅在受控目标允许写入且部署映射显式开启 `exec` 时才提供 `rw_exec`。需逐次审批并指定 `promoteOnTimeout=false`，不允许后台任务。远端命令以及符号链接的实际隔离依赖远端账号、容器和文件权限，插件路径规则不能代替目标端隔离。缺失远程执行证据、SSH 中断、超时等情况保留为待确认。人工核对后再重试。

本地工作区默认仅开放受限文件读取，写入模式另开放 `write` 和 `edit`。MCP 工具和远程命令需单次审批。调试仍会实际调用已启用的外部工具。运行时不开放本地交互式 shell、管理安装工具和独立子 Agent 派发，Team 协作统一通过 Frigate 工具执行。

## 隔离测试

- `node --test test/protocol.test.mjs` 验证 JSONL 边界、作用域、回执、重复请求与本地虚构镜像元数据，不监听端口。
- `node --test test/sdk.test.mjs` 使用锁定版本的真实 SDK 与 DSH 子进程，通过临时私有 Unix 套接字和回环地址上的模型模拟器检查两轮对话、平台操作、审批、提问、取消、MCP 与凭据来源。所有 home、会话和测试密钥均为临时数据。
- `node --test --test-name-pattern='loopback dsh-remote' test/sdk.test.mjs` 单独运行 D4 场景。测试在 `127.0.0.1` 随机端口创建纯内存 SFTP 服务，使用临时主机密钥，实际加载 dsh-remote、校验目录并读取模拟文件。断言收到远程标记、避开本地同名文件，移除信任后拒绝派发。该服务拒绝命令执行。
- [全链路脚本](../scripts/verify-local.mjs) 连接 Go 和 Runtime，在本机生成短期证书和独立工作空间。

这些测试不访问外部模型、真实 SSH 服务或用户密钥。生产环境仍需确认凭据来源、真实模型响应、远端主机身份、目录及中断证据。
