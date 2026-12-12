# Frigate

Frigate 在浏览器中管理 Agent、Team 与 Work。用户可以编辑和测试 Agent 草稿、发布版本、把通用工作分派给队长或单个 Agent，并在同一个 Work 中追踪协作、交付和运行记录。

设计见 [PRD](docs/prd.md) 和 [技术设计](docs/technical-design.md)。任务顺序与验证证据见[实施计划](docs/implementation-plan.md)。

[DSH 设置与鉴权](docs/dsh-settings.md) · [Runtime 安装和资源映射](runtime/README.md) · [本地与部署验收](docs/dsh-acceptance.md) · [集成设计](docs/dsh-integration.md)

## 推荐入口 · DSH v2

在 Unix 系统上使用 Go 1.22+、Node.js 24.9+ 和专用 PostgreSQL 数据库。Runtime 自带锁定版本的 DSH SDK 和 dsh-remote。无需全局安装 dsh，也不使用个人 Desktop 的配置。完整的安装、鉴权和初始化流程见[运维指南](docs/dsh-settings.md)。

1. 构建前端和 Runtime。设置独立的 `FRIGATE_ADMIN_PASSWORD`、`FRIGATE_DSH_HOME`、`FRIGATE_DSH_ROOTS`、`FRIGATE_DSH_V2_LAUNCHER` 与 `FRIGATE_DSH_V2_ARGS`。
2. 在 Settings 中以管理员身份检查 Runtime、关联模型凭据、添加提供方与模型、登记环境并设定默认值。
3. 在 Agents 选择资源并测试草稿。确认会话续接、权限和工作目录后发布。正式 Team 与 Work 保留原有派发方式。

仅验证本地集成可从仓库根目录运行以下命令。测试使用真实 DSH SDK、临时工作空间和仅监听回环的模拟模型，详见[验收指南](docs/dsh-acceptance.md)。

```sh
npm --prefix runtime ci --ignore-scripts
npm --prefix runtime run build
go build -o bin/frigate ./cmd/frigate
node scripts/verify-local.mjs
```

## 兼容入口 · 原有 v1 启动器

需要 Go、Node.js 20.9+ 和 PostgreSQL。建议使用单独的 PostgreSQL 数据库。Frigate 启动时创建所需表，同一个数据库只运行一个 Frigate 调度进程。

```sh
cd web
npm ci
npm run build
cd ..

export FRIGATE_DATABASE_URL='postgresql://frigate@127.0.0.1:5432/frigate?sslmode=disable'
export FRIGATE_DSH_LAUNCHER='/path/to/dsh-launcher'
go run ./cmd/frigate
```

打开 [本机工作台](http://127.0.0.1:8080)。服务从 `web/out` 提供已构建的前端。使用 `FRIGATE_ADDR` 可修改监听地址。在非回环地址监听时，设置 `FRIGATE_PASSWORD`，并在部署入口终止 TLS。v1 启动方式提供默认工作空间和共享认证。已有账户系统可在部署层接入。

| 环境变量 | 作用 |
| --- | --- |
| FRIGATE_DATABASE_URL | PostgreSQL 连接字符串 |
| FRIGATE_DSH_LAUNCHER | 管理员配置的可执行文件，接入既有 dsh/dsh-remote |
| FRIGATE_DSH_ARGS | 传给启动器的参数数组（JSON），例如 `["--profile","frigate"]`，参数含义由启动器定义 |
| FRIGATE_DSH_V2_LAUNCHER | v2 专用可执行文件。配置后新任务按 v2 派发 |
| FRIGATE_DSH_V2_ARGS | v2 参数数组，通常为含 `runtime/dist/index.js` 绝对路径的单元素数组 |
| FRIGATE_ADMIN_PASSWORD | 独立管理员登录，必须与 Basic 共享密码不同；也可使用可信身份网关 |
| FRIGATE_LOG_RETENTION_DAYS / FRIGATE_DEBUG_RETENTION_DAYS | 可选的正式执行日志、调试记录保留天数。默认 0，关闭自动清理 |
| FRIGATE_RESOURCES | 可选资源目录文件，内容为 `[{"kind":"skill","ref":"release-notes","name":"发布说明","version":"1"}]` |
| FRIGATE_CONCURRENCY | 服务器并发上限，默认 4 |
| FRIGATE_WEB_ROOT | 静态前端目录，默认 `web/out` |
| FRIGATE_MEMORY | 回环地址下可设为 `1` 启动临时演示，进程退出后数据清空 |

## v1 执行接入

[启动器契约](docs/dsh-launcher.md) 说明 dsh 运行入口如何接收配置、报告终态、回传日志和调用 Frigate 协作动作。生产启动器使用部署环境已有的 dsh-remote 安装和当前可用的启动方式。

若仅验证界面和协作闭环，可以使用仓库的确定性测试执行器：

```sh
FRIGATE_MEMORY=1 FRIGATE_DSH_LAUNCHER=node \
  FRIGATE_DSH_ARGS='["scripts/test-executor.mjs"]' go run ./cmd/frigate
```

创建并发布两个 Agent，用其中一个作为队长建立 Team，再新建一个分配给该 Team 的 Work。测试执行器会完成一次队长委派、成员回报和队长提交验收。它产生固定的演示报告。

## 验证

```sh
go test -race ./...
cd web
npm run typecheck
npm run build
```

设置 `FRIGATE_TEST_DATABASE_URL` 可在专用测试库中额外验证 PostgreSQL 持久化。测试会创建记录，选择可以丢弃的数据库。在老版本 Go 与较新 macOS 链接器组合出现 `LC_UUID` 错误时，测试可添加 `-ldflags=-linkmode=external`，本地构建后可用 `codesign --force --sign - <binary>` 对自行构建的程序签名。
