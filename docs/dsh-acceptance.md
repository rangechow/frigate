# Frigate 与 DSH 的验收记录

**2026 年 12 月 12 日 · 隔离本地环境**　执行范围为本机临时目录、专用 DSH home、回环端口、模拟模型与一次性测试数据库。没有使用个人 Desktop 的 Profile、个人 API Key、业务数据库或外部 SSH 主机。

[集成方案](dsh-integration.md)定义需求与协议。[设置与鉴权指南](dsh-settings.md)说明如何启动服务。[Runtime 说明](../runtime/README.md)收录了插件、工作区、Skills、MCP 与记忆映射示例。

## 验收结论

本次回归通过 24 个 Go 顶层测试（含 2 个隔离 PostgreSQL 用例）与 16 个 Runtime 测试。Go 在竞态检测模式下执行。前端 TypeScript 检查、生产构建和无头 Chrome 操作测试均通过。下面的结果按使用的真实组件与模拟组件区分。

| 阶段 | 本机验证的结果 | 对应证据 |
| --- | --- | --- |
| D1 启动与协议 | Go 启动真实 TypeScript Runtime 和 DSH SDK。识别版本、拒绝旧实例、区分接收与开始、保留丢失终态的观察状态。v1 团队演示继续工作 | [传输测试](../internal/dsh/process_test.go)、[Go 旧入口回归](../internal/frigate/integration_test.go) |
| D2 设置、鉴权和资源 | 管理员配置、模型测试、受管凭据加密与轮换、环境授权、写入中断核对、Skills 和 MCP 最小授权通过 | [设置测试](../internal/frigate/settings_test.go)、[SDK 集成测试](../runtime/test/sdk.test.mjs) |
| D3 会话与隔离 | 真实 DSH 在两个独立进程中复用会话，第二轮继续使用第一轮随机口令。调试不挂载正式工具与记忆，删除后回收调试存储 | [本地全链路](../scripts/verify-local.mjs)、[执行测试](../internal/frigate/execution_test.go) |
| D4 工作区 | 真实 dsh-remote 1.6.8 使用回环 SSH/SFTP 模拟器核对目录，读取带随机标记的文件。本机同名镜像内容不同。主机失去信任后任务在发给模型前被拒绝 | [临时 SFTP 服务](../runtime/test/sftp.mjs)、[部署验收脚本](../scripts/verify-deployment.mjs) |
| D5 平台工具 | DSH 工具调用产生平台评论、产物与动作回执。测过重复请求、历史重试确认、调试隔离与审批权限 | [动作入口](../internal/frigate/actions.go)、[执行测试](../internal/frigate/execution_test.go) |
| D6 Team | 真实 DSH 进程依次完成队长委派、成员登记报告、队长续接会话并提交验收，测试调用人类接口确认完成。工具选择由回环模型按预设序列生成 | [本地全链路](../scripts/verify-local.mjs) |
| D7 恢复与运维 | 协作停止、超时无回执、人工核对、会话清理、协议回退、指标与保留期通过。隔离 PostgreSQL 17.8 验证状态与事件回滚、重新打开和终态只提交一次 | [执行测试](../internal/frigate/execution_test.go)、[运行指标](../internal/frigate/metrics.go) |
| 浏览器 | 管理员登录与退出、密钥轮换、配置检查、Agent 测试、刷新后审批与问答、取消、重试、人工核对、Team 派发与验收，含 390 px 窄屏检查 | [Chrome 验收](../scripts/web-smoke.cjs)，执行器为 [test-v2.mjs](../scripts/test-v2.mjs) |

**仍需在目标部署上确认的边界。** 本机使用 DSH 与 SDK 0.2.2-rc.5、Node.js 26 和临时 HTTPS 模型模拟器。没有测真实提供方的权限、费用、模型对任务的自主判断或生产网络。SSH 目标由本机内存服务模拟，仅允许目录属性检查和读取指定文件。真实远程命令、写入、长任务中断和外部副作用仍由部署方在授权范围内验收。脚本不会自动确认未知执行。

## 一次复现本地检查

从项目根目录执行，要求 Unix、Go 1.22+、Node.js 24.9+、npm、OpenSSL。以下命令不需要提供模型凭据。

```sh
npm --prefix runtime ci --ignore-scripts
npm --prefix runtime test
npm --prefix web ci
npm --prefix web run typecheck
npm --prefix web run build
go vet ./...
go test -race ./...
go build -o bin/frigate ./cmd/frigate

node scripts/verify-local.mjs
node scripts/verify-local.mjs --remote-fixture
```

- 第一条本地脚本启动一次性内存工作空间和 HTTPS 模拟模型，经过正式 Go、SDK 和工具插件。第二条启动独立的内存 SSH/SFTP 服务，在本机运行下节的部署验收脚本，结束时移除本次临时文件。两者都只监听 127.0.0.1。
- Chrome 测试另需可用的 Playwright 和 Chromium。可用 `PLAYWRIGHT` 指定本机 Playwright 模块路径，`CHROME` 指定浏览器可执行文件。运行 `node scripts/verify-local.mjs --browser`。该模式使用独立的协议执行器，便于稳定重现审批、断线和重试。
- macOS 上旧版 Go 链接失败时，测试与构建添加 `-ldflags=-linkmode=external`。若本机构建的二进制被系统拒绝启动，可用 `codesign --force --sign - bin/frigate` 进行本地签名。脚本默认运行 `bin/frigate`，可通过 `FRIGATE_BIN` 指定自己的构建产物。
- PostgreSQL 两项测试默认跳过。只在临时空库中设置 `FRIGATE_TEST_DATABASE_URL`，再运行 `go test -race -run Postgres -count=1 ./internal/frigate`。测试会创建表、写记录和更新测试工作空间，不能指向现有业务库。

## 目标部署验收脚本

[verify-deployment.mjs](../scripts/verify-deployment.mjs) 默认不会提交请求。仅当具备明确授权、独立的测试部署、已登记模型和只读远端环境时启用。脚本会真实调用模型，创建并保留测试 Agent、调试会话、Work、评论和执行记录，便于审计。需要允许测试 Agent 的调试和正式派发。脚本不接收提供方密钥或 SSH 私钥。

1. 在测试工作区根目录准备一个只含一行非敏感随机标记的文本文件。标记为 12 到 100 个英文字母、数字、短横线或下划线。本地镜像不要放同一标记。
2. 开启权限管理后，通过部署方的安全方式设置个人管理员账号 `FRIGATE_TEST_USERNAME` 与密码 `FRIGATE_TEST_PASSWORD`。旧部署迁移前沿用 `FRIGATE_ADMIN_PASSWORD`。已开启共享 Basic 认证时还需 `FRIGATE_PASSWORD`。脚本支持直连回环或 HTTPS 管理员登录。它拒绝重定向，不会自动通过审批。
3. 替换下方占位配置，明确启用一次只读验收。工作区须有 `access=read`，并已由 dsh-remote 建立主机信任。

```sh
export FRIGATE_TEST_URL='https://frigate-test.example.invalid'
export FRIGATE_TEST_MODEL='registered-test-model'
export FRIGATE_TEST_ENVIRONMENT='registered-read-only-remote'
export FRIGATE_TEST_MARKER_FILE='sample.txt'
export FRIGATE_TEST_MARKER='replace_with_test_marker'
FRIGATE_ACCEPTANCE=remote-read-only node scripts/verify-deployment.mjs
```

脚本逐项核对运行时、环境和模型，验证两轮会话，创建一项要求读取标记文件并回报的工作。只有实际目录、执行环境、`rw_read_file` 成功事件、平台评论作者 Run 和标记全文都正确时才通过。最后发起一轮无工具对话，在 running 后请求取消并等待明确 cancelled。若模型完成得太快，脚本会按停止未得到验证退出。该检查无法证明已经启动的远端系统进程被终止。

出现中断、审批、状态待确认或不匹配时，根据输出的测试对象 ID 核对实际结果。未知状态不自动重跑。若需清理测试历史，由具备权限的操作者核对影响范围后再处理。

## 与设计基线的具体差异

- 部署通过两套独立启动器路径选择协议。设置 `FRIGATE_DSH_V2_LAUNCHER` 后，允许名单外的任务显示不可用。停用入口后，已有 v2 队列保留原绑定并等待恢复或明确取消。历史重试沿用原授权主体，使用独立会话，不改写主会话指针。
- DSH 已保存的密钥支持只读关联与来源核对。浏览器写入的新密钥使用 Frigate 的独立 AES-GCM 文件存储，主密钥由部署提供。远端机器及 MCP 的实际授权由受管插件配置解析。浏览器不编辑机器私钥或直接修改 DSH 的凭据文件。
- 当已绑定资源的版本、物理映射或权限不再可用时，系统拒绝派发并说明原因。调整默认项不会改变现有绑定。没有跨版本自动迁移或自动回滚外部操作的能力。
- 没有可靠的远端状态查询时，服务重启后保留待确认状态并占用相应工作区，由具备核对权限的操作者记录实际结果。保留期默认关闭。显式配置后按小时检查，正式执行只清理事件日志，保留 Run、版本、结果和审计。调试保留期清理整段已结束的调试历史及受管会话。活跃和待确认项保留。

