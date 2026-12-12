# Frigate 从源码安装到独立目录

从 Frigate 0.4.0 起，可以在有源码的机器上用[安装脚本](../scripts/install.sh)构建并安装独立工作台。完成后可移走源码、切换分支或清理开发目录，已安装的程序仍可从任意目录启动。

## 1 准备环境

- **构建机器**使用 macOS 或 Linux，准备 Go 1.22+、Node.js 24.9+ 和 npm。macOS 需要 Xcode 命令行工具进行外部链接和本机签名。首次安装通常需要下载依赖。
- **运行机器**与构建机器相同。安装保留 Node.js 的绝对路径，运行时无需 Go、npm、Git 或全局 DSH。切换 Node 安装位置后，请用新 Node 执行一次升级。
- **正式服务**需要专用 PostgreSQL 数据库和独立管理员密码。安装器不会安装系统依赖、创建数据库、导入旧部署或注册开机启动。仅想体验功能可使用 [README 中的本机演示](../README.md)。

## 2 首次使用

在源码根目录运行，指定一个有写权限的独立空目录。目录不存在时自动创建，无需管理员权限。请使用将来运行服务的账号安装。

```sh
./scripts/install.sh --prefix "$HOME/apps/frigate"
```

安装成功后，终端列出产品版本、实际安装路径、配置文件位置、自检结果和下一步命令。即使没有数据库和模型密钥，也能完成安装。安装结束时没有常驻进程。

| 操作 | 命令 | 结果 |
| --- | --- | --- |
| 先看安装计划 | `./scripts/install.sh --prefix "$HOME/apps/frigate" --dry-run` | 显示依赖版本、目标路径和拟执行的操作，不构建、不写目标目录 |
| 重新自检 | `"$HOME/apps/frigate/bin/frigate" check` | 在临时环境检查网页和 Runtime，不读写业务库，不发起模型请求 |
| 启动工作台 | `"$HOME/apps/frigate/bin/frigate" start` | 使用已保存的配置和部署环境，在前台运行，默认监听 `127.0.0.1:8080`，按 Ctrl+C 停止 |
| 更新程序 | `./scripts/install.sh --prefix "$HOME/apps/frigate" --upgrade` | 停服后安装当前源码构建的新版本，保留配置和数据，成功后提示手动启动 |

### 配置后启动

1. 打开 `$HOME/apps/frigate/etc/frigate.env`，填写 `FRIGATE_DATABASE_URL` 和 `FRIGATE_ADMIN_PASSWORD`。也可由进程环境注入，环境值优先。首次连接时服务自动建表，同一数据库只运行一个调度进程。
2. 要给 Agent 使用本地目录，请先建立一个独立工作区，再填写 `FRIGATE_DSH_ROOTS`。保留默认回环地址和调试权限，将下面的 `/srv/agent-workspaces` 换成实际绝对路径。

   ```ini
   FRIGATE_ADDR=127.0.0.1:8080
   FRIGATE_DSH_V2_ALLOW=debug
   FRIGATE_DSH_ROOTS=/srv/agent-workspaces
   ```

3. 运行 `"$HOME/apps/frigate/bin/frigate" start`，打开[本机工作台](http://127.0.0.1:8080)。按首次启动向导验证部署者并创建个人管理员。已有业务数据按[人员与权限说明](people-permissions.md)迁移。登录后按[部署指南](dsh-settings.md)接入凭据、模型和工作区。需要正式派发时将已有的 `FRIGATE_DSH_V2_ALLOW` 改为 `debug,work` 并重启。

配置文件支持每行一个 `FRIGATE_*` 或 `DEEPSEEK_API_KEY` 键值对。整行注释用 `#` 开头。值可用成对的单引号或双引号包裹，按字面读取，不展开 `$HOME`、`~` 或命令。请勿重复定义键。自定义模型凭据变量通过进程环境注入。对外提供访问前，按[鉴权说明](dsh-settings.md)设置与管理员密码不同的共享密码和 HTTPS 入口。

管理员账号失联时，先停服并备份专用数据库，再按[人员与权限中的恢复步骤](people-permissions.md#52-本地账号的生命周期)执行 `"$HOME/apps/frigate/bin/frigate" recover-admin owner`，将 `owner` 换成目标管理员用户名。

## 3 安装内容与数据边界

| 位置 | 内容 | 更新时如何处理 |
| --- | --- | --- |
| `<prefix>/bin/frigate` | 固定的启动与自检入口 | 命令路径保持不变 |
| `<prefix>/current` | 指向 `releases/` 中当前版本的链接 | 新版通过自检后一次切换 |
| 每个版本目录 | Go 可执行文件 `bin/frigate`、完整的 `web/out/`、`runtime/dist/`、Runtime 的包清单、锁文件及生产依赖、`VERSION` 和安装清单 | 整套替换，保留上一版供排查 |
| `<prefix>/etc/frigate.env` | 当前用户所有的本机配置，权限 `0600`。首次只写非敏感默认值和填写说明 | 仅在缺失时创建，新增选项见 `etc/frigate.env.example` |
| `<prefix>/var/dsh/` | 私有 DSH home、Profile 与会话，权限 `0700` | 原样保留。使用外部 home 时沿用原路径 |
| 独立 PostgreSQL、可选凭据目录、Agent 工作区 | 业务数据、加密凭据和用户文件 | 由部署者管理，安装器不迁移、不清理 |

源码、`.git`、开发机的 `.env`、Web 构建依赖和测试执行器不会进入版本目录。每个旧版本包含完整依赖，升级前请预留空间。**删除整个安装目录会丢失其中的本机配置与 DSH 会话。** 移除前先备份，安装器不自动清除旧版或用户数据。

## 4 安装和启动规则

1. **检查环境。** 安装器会打印工具的实际路径和版本。如果机器上有多个 Node，请先用 `node --version` 核对。比如 Apple Silicon 的 Homebrew 已安装合适版本时，可用 `PATH="/opt/homebrew/bin:$PATH" ./scripts/install.sh --prefix "$HOME/apps/frigate" --dry-run` 预览，再移除 `--dry-run` 安装。
2. **保护目录。** `--prefix` 必填，接受含空格和中文的绝对路径，请避免 `..` 路径段。解析符号链接后拒绝根目录、与源码相互包含的路径及无法识别的非空目录。并发安装到同一目录时仅允许一个继续。
3. **构建和检查。** 在临时目录按[仓库构建步骤](../README.md#开发与验证)构建当前工作树，包含尚未提交的源码变更，不改写开发目录下的依赖或构建输出。构建进程不继承业务凭据。按 Runtime 锁文件安装生产依赖。使用候选版本完成第 5 节的自检后再启用。失败时非零退出，给出失败步骤和修复建议，清理本次临时文件。
4. **自动定位程序。** 启动入口负责设置三个变量，忽略终端和配置文件中的同名旧值。`FRIGATE_WEB_ROOT` 指向 `current/web/out`，`FRIGATE_DSH_V2_LAUNCHER` 指向安装时选定的 Node，均为绝对路径。`FRIGATE_DSH_V2_ARGS` 是包含 `current/runtime/dist/index.js` 绝对路径的 JSON 数组。启动前检查 Node 仍可用，缺少组件时明确报错。
5. **配置与授权。** 默认不授权工作区，普通本地工作区与安装目录、配置或私有数据目录不得相互包含。已登记的[远程镜像](../runtime/README.md#远程工作区)可单独授权。外部 `FRIGATE_DSH_HOME` 和可选的 `FRIGATE_CREDENTIAL_DIR` 需事先建好，归运行账号所有且权限为 `0700`。
6. **正式启动。** 缺少数据库连接或管理员密码时列出变量名并退出。`start` 忽略 `FRIGATE_MEMORY` 和旧版 v1 启动器配置，拒绝显式为空的 `FRIGATE_DSH_V2_ALLOW`，避免意外开放全部派发。不要把秘密写进命令参数或提交到源码库。

## 5 自检和升级

**自检范围。** 安装器和 `check` 都会从临时目录启动一次服务，使用私有 home、随机回环端口、一次性管理员密码和内存存储。自检自动隔离 `FRIGATE_DATABASE_URL`、模型凭据与部署配置，逐项报告结果，结束或超时后停止临时进程并清理文件。业务库、模型权限和远程工作区还需在正式环境单独检查。

- `GET /healthz` 返回 200 和 `status=ok`。该[接口](../internal/frigate/http.go)只验证存储。
- `GET /` 返回本次构建的首页，页面引用的 JS、CSS 可加载。
- 在隔离环境初始化管理员、退出并检查匿名只读权限，再以个人管理员账号登录，调用 `POST /api/settings/runtime/check`，轮询 `GET /api/settings/checks/{id}` 直至 `passed`。不进行模型或远端环境测试。

**识别当前构建。** 产品版本只读取仓库根目录的 [VERSION](../VERSION)。安装清单另记构建标识，根据参与构建的源文件、依赖清单和锁文件、产品版本、工具链版本及目标平台计算。相同构建重复安装直接报告已安装。即使产品版本相同，构建标识有变化也必须显式指定 `--upgrade`。

**停服更新。** 更新前核对在途任务，停止旧服务，并按[部署指南](dsh-settings.md)备份数据库、配置、DSH home 和受管凭据，单独保管主密钥。回到源码目录运行 `./scripts/install.sh --prefix "$HOME/apps/frigate" --upgrade`，完成后重新运行 `start`。新版启用前失败，原入口仍指向旧版。新版连接过业务库后，切回程序前须核对数据兼容性，安装器不自动回退数据库。

**目录锁。** `start` 和安装器共用 `<prefix>/.frigate.lock`。正常退出时自动释放。进程异常终止后，可用 `readlink "$HOME/apps/frigate/.frigate.lock"` 查看持锁操作及进程号。确认安装器、启动入口和 Go 服务均已停止后，才能手动移除残留锁。直接运行版本目录里的 Go 程序会绕过目录锁和安装配置。

**保留执行绑定。** 启动入口将 Runtime 编译产物、包清单和已安装生产依赖锁文件的摘要与部署方设置的标记组合为传给服务的 `FRIGATE_DSH_RELEASE`。仅更新前端时标记不变。外部 Profile 或资源映射更新时，请同步修改部署标记。[已绑定旧入口的执行](../internal/frigate/plan.go)可能等待恢复，不能自动换用新环境。

## 6 验收标准

在仓库根目录运行 `node --test scripts/installation/*.test.mjs` 检查启动规则，再运行 [`node scripts/verify-installation.mjs`](../scripts/verify-installation.mjs) 验证真实构建与升级。仅在提供可丢弃的独立空库 `FRIGATE_TEST_DATABASE_URL` 时运行持久化场景，测试会写入数据。

| 编号 | 操作 | 通过条件 |
| --- | --- | --- |
| I-01 | 普通用户在含中文和空格的空目录安装，不提供数据库或模型密钥 | 一条命令完成构建和自检，输出可复制的启动步骤，不留下运行进程 |
| I-02 | 移走测试源码，保留指向原仓库的旧路径变量，从另一目录运行已安装的 `check`，只提供系统工具和 Node.js | 健康检查、首页、JS、CSS、Runtime 全部通过，不访问原仓库 |
| I-03 | 使用过低版本的 Node、无写权限目录、指回源码的链接或无关非空目录 | 构建前失败，指出具体原因，目标和源码原有内容不变 |
| I-04 | 未配置数据库就启动，随后使用独立测试库和管理员密码启动 | 首次明确列出缺失项，配置后可登录并在重启后读到此前创建的 Agent |
| I-05 | 修改本机配置并留下会话，再重复安装和执行一次升级 | 配置和会话未被覆盖，已有工作记录可查，启动命令不变 |
| I-06 | 在更新时模拟依赖安装失败、缺少首页或 Runtime 检查失败 | 非零退出，旧版仍可启动，配置、数据和其他目录不变 |
| I-07 | 在安装进程环境中放入测试用连接串和假密钥 | 自检不连接指定数据库，不调用模型，输出、清单和生成的配置均不含测试秘密 |
| I-08 | 重跑安装，再只修改前端源码并重跑，不改产品版本 | 第一次不新增版本目录，第二次提示显式升级。升级后页面更新，Runtime 标记保持不变 |
