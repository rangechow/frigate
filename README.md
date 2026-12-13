# Frigate

Frigate 是一个可自托管的 AI 智能体协作工作台。你可以在浏览器里把调研、文档编写或代码测试交给单个 Agent，也可以组建团队，由队长分派任务、汇总结果，再交给你验收。

[安装指南](docs/installation.md) · [部署配置](docs/dsh-settings.md) · [当前版本](VERSION) · [变更日志](CHANGELOG.md) · [MIT 许可证](LICENSE)

| 入口 | 可以做什么 |
| --- | --- |
| **Agents** | 编写提示词，选择模型、技能和执行环境，在独立会话中测试草稿并发布版本。 |
| **Teams** | 指定队长和成员职责，查看团队进度，也可以用 [Webhook](docs/team-webhook.md) 接收业务数据并自动派发工作。 |
| **Works** | 立即派发或[定时安排工作](docs/work-schedules.md)，在列表或看板中跟进，补充要求、回答提问、查看日志和验收交付物。 |
| **Settings** | 管理[人员与权限](docs/people-permissions.md)、模型凭据和工作区，检查运行环境，核对执行结果。 |

## 从源码安装

在 macOS 或 Linux 上准备 Go 1.22+、Node.js 24.9+ 和 npm。在仓库根目录执行以下命令，可将路径改成任意有写权限的独立空目录。

```sh
./scripts/install.sh --prefix "$HOME/apps/frigate"
```

安装器构建当前工作树，使用临时内存存储检查工作台和 DSH Runtime。安装和自检都无需数据库或模型密钥。安装完成后可移走源码，保留安装时使用的 Node.js。

通过进程环境或 `$HOME/apps/frigate/etc/frigate.env` 设置专用数据库连接 `FRIGATE_DATABASE_URL` 和独立管理员密码 `FRIGATE_ADMIN_PASSWORD`，再从任意目录启动。

```sh
"$HOME/apps/frigate/bin/frigate" start
```

打开[本机工作台](http://127.0.0.1:8080)，首次按向导验证部署密码，创建个人管理员账号。按 Ctrl+C 停止。默认只开放调试。配置工作目录、检查安装或停服升级见[安装指南](docs/installation.md)。仅想体验工作台时可直接运行下面的演示。

## 🚀 本机演示

想先查看一套已有数据的工作台示例，可以浏览[演示数据核对清单](demo/README.md)和[原始记录](demo/preview.json)。下方命令从空工作台启动，不会自动加载快照。

准备 Go 1.22+、Node.js 20.9+ 和 npm。在仓库根目录运行以下命令。演示使用内存存储和[测试执行器](scripts/test-executor.mjs)，无需 PostgreSQL 或模型密钥，服务退出后演示数据即清空。

```sh
npm --prefix web ci
npm --prefix web run build

env -u FRIGATE_DATABASE_URL -u FRIGATE_DSH_V2_LAUNCHER \
  FRIGATE_ADDR=127.0.0.1:8080 FRIGATE_MEMORY=1 \
  FRIGATE_DSH_LAUNCHER=node \
  FRIGATE_DSH_ARGS='["scripts/test-executor.mjs"]' \
  go run ./cmd/frigate
```

打开 [本机工作台](http://127.0.0.1:8080)，试一次从派发到验收的完整流程。

1. 在 **Agents** 新建并发布两个 Agent，分别命名为「编辑」和「研究员」。
2. 在 **Teams** 新建「调研组」，指定「编辑」为队长，添加「研究员」为成员并保存。
3. 点击 **派发工作**，将标题填为「整理测试报告」，选择 **预览并确认**，再点击 **保存并派发**。
4. 在工作详情中查看委派记录和预设的「验证报告」。状态变为 **待验收** 后，点击 **确认完成**。

如果端口已被占用，将命令中的 `8080` 换成空闲端口，并用新端口访问工作台。按 `Ctrl+C` 停止服务。

## 邀请别人浏览或协作

**开放模式下，所有能进入工作台的人都拥有管理员权限。** 全新的无身份配置本机演示默认开放，仅用于可信环境。需要展示给别人时，在 **Settings → 人员与权限** 点击「开启权限管理」，先在启动终端提示的私有文件中读取一次性初始化码。已设置独立管理员密码的部署用该密码验证，已接入身份网关的部署可使用网关管理员。

1. 确认首位管理员、访客可见范围和受影响执行。开启后当前浏览器自动登录，未登录的访客直接以**查看者**身份浏览，无需注册。
2. 用无痕窗口检查展示效果。**访问者可浏览整个工作台**，包括未发布草稿、Prompt、评论、Webhook 输入和正式日志。请先检查自由文本中的敏感内容。
3. 在人员列表添加**开发者**，单独交付临时密码。同事在原页面登录、设置个人密码后即可修改共享资源。**管理员**还可配置系统、管理人员、审批工具调用和核对异常执行。

关闭权限管理需重新验证管理员，账号与角色保留。内存演示重启会清空业务和账号数据。已有数据库首次升级后可从「迁移权限」进入向导，详情见[开关、迁移与恢复](docs/people-permissions.md)。

## 在 Works 安排定时任务

权限管理开启时，先以开发者或管理员身份登录。打开 **Works → 定时任务** 查看和管理所有计划，或从以下入口开始。

| 需求 | 操作 |
| --- | --- |
| 周一 09:00 启动一次调研 | 在「新建 Work」选择「指定时间」，到时新建工作。如果今天就要补资料，选择「现在建单，到点启动」 |
| 每周一至周五派发日报 | 选择「周期重复」，设置时区、负责人和模板。标题可用 `构建日报 {{scheduled_date}}`。每次生成独立编号，分别验收 |
| 每小时回到当前工作检查进展 | 在工作详情选择「定时跟进本 Work」，填写跟进要求。可选单次，或设置重复规则和结束日期 |

预览后再启用。最短重复间隔为 15 分钟。计划时刻是开始派发的时间，实际启动取决于执行资源。默认有相关活跃执行就跳过本轮周期任务。周期新建还可要求所有前期工作已完成或已取消。暂停计划只阻止未来触发，已入队的执行可从 Work 单独停止。

服务端在浏览器关闭后继续调度。停机恢复时单次最多迟到 1 小时，周期只补发 5 分钟内最近的一期，主动暂停期间不补发。正式部署用 PostgreSQL 保存计划，内存演示重启会清空。执行身份为 `shared/user`。Codex 任务继承[系统认证](docs/codex.md#自动化授权)，个人订阅计划须由本人保存。详见[权限、触发历史与部署说明](docs/work-schedules.md)。

## 通过 Team Webhook 派发工作

1. 打开 **Teams → 团队详情 → Webhook**。入口默认停用。权限管理开启时，请先以开发者或管理员身份登录。
2. 填写标题、工作要求和关键词，例如 `ERROR`。粘贴一条样例测试过滤，确认后勾选 **启用接收** 并保存。
3. 复制地址，在调用方将其保存为 `WEBHOOK_URL`。未启用独立密钥时，持有该地址即可投递。涉及 Codex 个人订阅的 Team 必须由订阅本人启用独立密钥。密钥仅在生成时显示，请保存在可信调用方的 `WEBHOOK_SECRET` 中。以下示例使用密钥验证。

```sh
curl --request POST "$WEBHOOK_URL" --header "Authorization: Bearer $WEBHOOK_SECRET" --data-binary 'ERROR 订单服务连接超时'
```

收到 `202` 后可在 **投递记录** 中按回执编号打开 Work。开启触发冷却会只处理时间窗口内的第一条命中消息。开启未结束工作拦截后，待验收和已阻塞的 Webhook 工作也会阻止新消息。被忽略的消息只保留投递记录，之后不会补发。

部署时通过 HTTPS 暴露 `/hooks/`，在反向代理上隐藏路径中的凭证，避免将完整地址写入访问日志。请保留工作台和 `/api/` 的原有访问限制。详见[接口回执、配置和容量](docs/team-webhook.md)。

## 🔌 接入真实模型

Frigate 内置 Runtime 通过 v2 协议接收任务，默认使用 DeepSeek Harness（DSH），也支持[按 Agent 选用 Codex CLI](docs/codex.md)。两种引擎可以在同一 Team 分工，共用已登记的本地或远程工作区。项目已锁定 DSH SDK 和 `dsh-remote` 的版本，无需全局安装 `dsh`。

在 Unix 系统上准备 Go 1.22+、Node.js 24.9+、npm 和专用 PostgreSQL 数据库。Frigate 启动时自动建表，同一数据库只运行一个调度进程。

1. 按[部署指南](docs/dsh-settings.md)构建前端和 Runtime，配置数据库、独立管理员密码、模型凭据和工作目录，启动服务。
2. 完成首次初始化后，以个人管理员身份登录，进入 **Settings** 中的 **DSH Runtime**（启用 Codex 后为 **运行时**）检查运行环境。选择 Codex 后，在「Codex 认证」统一设置[个人 ChatGPT](docs/codex.md#使用-chatgpt-订阅)或[团队 API Key](docs/codex.md#使用-api-key)，再添加模型并检查工作目录。
3. 在 **Agents** 中单选 LLM Harness 和兼容的模型。测试草稿，核对工具权限和会话续接后发布。
4. 部署指南中的 `FRIGATE_DSH_V2_ALLOW=debug` 仅开放调试。要向所有 Agent 和团队派发正式工作，将其改为 `FRIGATE_DSH_V2_ALLOW=debug,work` 并重启服务。

### 常用配置

| 环境变量 | 用途 |
| --- | --- |
| `FRIGATE_ADDR` / `FRIGATE_WEB_ROOT` | 监听地址与静态文件目录，默认为 `127.0.0.1:8080` 和 `web/out`。 |
| `FRIGATE_DATABASE_URL` | PostgreSQL 连接字符串。设置后优先于本机演示的 `FRIGATE_MEMORY=1`。 |
| `FRIGATE_PASSWORD` / `FRIGATE_ADMIN_PASSWORD` | 共享入口密码与首次初始化所用的独立管理员密码，两者须不同。监听非回环地址时必须设置共享密码，并在部署入口启用 HTTPS。 |
| `FRIGATE_DSH_HOME` / `FRIGATE_DSH_ROOTS` | DSH 专用配置目录与允许访问的工作根目录。多个根目录用逗号分隔。 |
| `FRIGATE_DSH_V2_LAUNCHER` / `FRIGATE_DSH_V2_ARGS` | Node.js 可执行文件与 JSON 参数数组，参数中指定 `runtime/dist/index.js` 的绝对路径。 |
| `FRIGATE_CODEX_BIN` / `FRIGATE_CODEX_RELEASE` | 可选的 Codex CLI 绝对路径和部署版本标记。启用后按 [Codex 指南](docs/codex.md)选择 ChatGPT Login 或 API Key。 |
| `FRIGATE_RESOURCES` / `FRIGATE_DSH_RESOURCES` | 工作台中的资源目录与执行端的[资源映射文件](runtime/README.md)。 |
| `FRIGATE_CONCURRENCY` | 服务端并发上限，默认 4。 |
| `FRIGATE_LOG_RETENTION_DAYS` / `FRIGATE_DEBUG_RETENTION_DAYS` | 正式执行日志与调试记录的保留天数，默认均为 0，关闭自动清理。 |

<details>
<summary>兼容已有的 v1 启动器</summary>

准备 Go 1.22+、Node.js 20.9+、npm 和专用 PostgreSQL 数据库。构建前端后，设置 `FRIGATE_DATABASE_URL`，在未配置 `FRIGATE_DSH_V2_LAUNCHER` 的终端中运行以下命令。

```sh
export FRIGATE_DSH_LAUNCHER='/path/to/dsh-launcher'
export FRIGATE_DSH_ARGS='["--profile","frigate"]'
go run ./cmd/frigate
```

将示例路径和参数替换为部署环境使用的值。参数为可选的 JSON 数组。输入、事件和协作动作见 [v1 启动器契约](docs/dsh-launcher.md)。

</details>

## 开发与验证

在仓库根目录运行。以下检查需要 Node.js 24.9+ 和 OpenSSL。本地集成脚本会启动临时工作区，使用真实 DSH SDK 和仅监听本机的模拟模型。

```sh
npm --prefix web ci
npm --prefix web run typecheck
npm --prefix web run build

npm --prefix runtime ci --ignore-scripts
npm --prefix runtime test

go vet ./...
go test -race ./...
go build -o bin/frigate ./cmd/frigate
node scripts/verify-local.mjs
node scripts/verify-webhook.mjs
```

- **Codex 与混合团队验收**先设置 `export FRIGATE_CODEX_BIN="$(command -v codex)"`，再运行 `npm --prefix runtime test` 和 `node scripts/verify-local.mjs --codex`。后者使用临时内存服务、真实 Codex 和 DSH 进程、本机模拟模型。详见[验证说明](docs/codex.md#验证)。
- **ChatGPT 订阅验收**运行 `node scripts/verify-chatgpt.mjs`。使用模拟 OAuth 和 CLI，不访问真实账号。两种 Codex 验收都包含计划和 Webhook，加 `--wait-for-slot` 可等待真实到点派发。可另用[临时 PostgreSQL 验证停服续接](docs/codex.md#验证)。
- **人员权限验收**先构建前后端，再运行 `node scripts/viewer-smoke.cjs`。使用两个独立浏览器会话检查开放模式、首次开启、匿名浏览、开发者激活、降级、停用和再次开启。需要 Playwright 和 Chromium，可设置 `PLAYWRIGHT` 和 `CHROME` 指定路径。
- **Webhook 负载验收**会启动本机测试进程，使用测试执行器在 60 秒内接收 6,000 条请求，核对 5,700 条过滤记录和 300 条独立 Work。默认使用内存，设置 `FRIGATE_TEST_DATABASE_URL` 时会向该库写入数据，请使用独立的可丢弃空库。
- **PostgreSQL 测试**会写入数据。要启用这些测试，运行 `go test` 前将 `FRIGATE_TEST_DATABASE_URL` 指向可丢弃的空库。
- **安装测试**运行 `node --test scripts/installation/*.test.mjs`。运行 `node scripts/verify-installation.mjs` 会在临时源码副本构建两次，验证安装、脱离源码自检和升级。设置 `FRIGATE_TEST_DATABASE_URL` 时会向该库写入数据，额外验证停服升级和重启，请单独提供可丢弃的空库。
- **定时任务验收**运行 `FRIGATE_SCHEDULE_LOAD=1 go test -run '^TestScheduleLoad$' -count=1 -v ./internal/frigate`，测量 100 个计划同时到期的入队延迟。默认使用内存，若指定 `FRIGATE_TEST_DATABASE_URL` 请单独准备一个可丢弃的空库。已构建前后端后，可用 `node scripts/schedule-smoke.cjs` 验证三种场景。需要 Playwright 和 Chromium，可用 `PLAYWRIGHT` 指向 Playwright 模块，`CHROME` 指向浏览器可执行文件。
- **macOS** 上若遇到 `LC_UUID` 错误，在 `go run`、`go test` 或 `go build` 后添加 `-ldflags=-linkmode=external`。若本机构建的服务签名无效，执行 `codesign --force --sign - bin/frigate` 后重试。

## 📚 项目文档

- [人员与权限](docs/people-permissions.md)
- [Runtime 安装与资源映射](runtime/README.md) · [本地与部署验收](docs/dsh-acceptance.md)
- [产品需求](docs/prd.md) · [技术设计](docs/technical-design.md) · [DSH 集成设计](docs/dsh-integration.md) · [实施计划](docs/implementation-plan.md)
- [版本与变更日志维护约定](AGENTS.md)
