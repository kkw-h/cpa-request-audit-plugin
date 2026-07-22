# 本地 Docker 安装 CPA 与审计插件实现计划

> **面向 AI 代理的工作者：** 必需子技能：使用 superpowers:subagent-driven-development（推荐）或 superpowers:executing-plans 逐任务实现此计划。步骤使用复选框（`- [ ]`）语法来跟踪进度。

**目标：** 在 Apple Silicon macOS 上通过 Docker Compose 启动仅限本机访问的 CPA，并加载本仓库的请求审计插件。

**架构：** 一次性 `plugin-builder` 服务在官方 Go 1.26 Linux 镜像内编译 CGO 动态库到持久化插件目录；`cpa` 服务在构建成功后运行官方 CPA 镜像，挂载配置、认证、日志、插件和审计数据目录。真实密钥存放在不跟踪的 `config.local.yaml`，仓库只保留安全的示例配置。

**技术栈：** Docker Desktop、Docker Compose、Go 1.26、CGO、CLIProxyAPI v7 插件 ABI、SQLite

---

## 文件结构

- 创建 `Dockerfile.plugin`：只负责在 Linux 容器中编译 `request-audit.so`。
- 创建 `compose.yaml`：编排插件构建与 CPA 服务，声明本地端口和持久化挂载。
- 创建 `config.example.yaml`：无真实密钥、无外部 webhook 的 CPA 配置模板。
- 创建 `config.local.yaml`：实际运行配置，由安装步骤生成且不纳入版本控制。
- 修改 `.gitignore`：忽略密钥、认证、日志、插件二进制与明文审计数据库。
- 修改 `README.md`：记录启动、停止、查询密钥和验证命令。

### 任务 1：定义安全的本地运行文件

**文件：**
- 创建：`Dockerfile.plugin`
- 创建：`compose.yaml`
- 创建：`config.example.yaml`
- 修改：`.gitignore`

- [ ] **步骤 1：写入 Compose 结构测试并确认当前失败**

运行 `test -f Dockerfile.plugin && test -f compose.yaml && test -f config.example.yaml`。

预期：命令非零退出，因为三个文件尚不存在。

- [ ] **步骤 2：创建插件构建文件**

`Dockerfile.plugin` 使用 `golang:1.26-bookworm`，安装 C 编译工具，下载模块并执行：

```dockerfile
RUN CGO_ENABLED=1 GOOS=linux go build -buildmode=c-shared -o /out/request-audit.so .
```

- [ ] **步骤 3：创建 Compose 编排**

`compose.yaml` 定义一次性 `plugin-builder` 服务和官方镜像 `eceasy/cli-proxy-api:latest` 的 `cpa` 服务。`cpa` 必须依赖构建成功，端口使用 `127.0.0.1:8317:8317`，并分别挂载 `config.local.yaml`、`auths`、`logs`、`plugins` 和 `data`。

- [ ] **步骤 4：创建配置模板**

`config.example.yaml` 必须包含 `host: ""`、`port: 8317`、禁用远程管理、示例密钥、`plugins.enabled: true`、`plugins.dir: plugins`，以及 `request-audit` 的 `database_path: /CLIProxyAPI/data/request-audit.db`。`webhooks` 设置为空数组。

- [ ] **步骤 5：保护运行数据**

向 `.gitignore` 添加：

```gitignore
config.local.yaml
auths/
logs/
plugins/
data/
dist/
```

- [ ] **步骤 6：验证静态配置**

运行 `docker compose -f compose.yaml config --quiet`。

预期：退出码为 0，无 YAML 或 Compose 校验错误。

- [ ] **步骤 7：提交运行文件**

```bash
git add Dockerfile.plugin compose.yaml config.example.yaml .gitignore
git commit -m "feat: 添加 CPA Docker 本地运行配置"
```

### 任务 2：生成本地密钥并构建启动

**文件：**
- 创建：`config.local.yaml`（不跟踪）
- 创建：`auths/`、`logs/`、`plugins/linux/arm64/`、`data/`（不跟踪）

- [ ] **步骤 1：确认 Docker 引擎可用**

运行 `docker info --format '{{.ServerVersion}}'`，预期输出 Docker Engine 版本号。

- [ ] **步骤 2：生成实际配置**

复制 `config.example.yaml` 为 `config.local.yaml`，用两个独立的 `openssl rand -hex 24` 值替换示例 API Key 和 Management Key；不得把密钥输出到任务回复或 Git diff。

- [ ] **步骤 3：准备持久化目录**

运行 `mkdir -p auths logs plugins/linux/arm64 data`，预期四个目录存在且可写。

- [ ] **步骤 4：构建插件**

运行：

```bash
docker compose run --rm plugin-builder
file plugins/linux/arm64/request-audit.so
```

预期：构建退出码为 0，`file` 输出包含 `ELF 64-bit`、`ARM aarch64` 和 `shared object`。

- [ ] **步骤 5：启动 CPA**

运行 `docker compose up -d cpa` 和 `docker compose ps`。

预期：`cpa` 状态为 running，端口为 `127.0.0.1:8317->8317/tcp`。

### 任务 3：验证安装并补充运维文档

**文件：**
- 修改：`README.md`

- [ ] **步骤 1：检查启动与插件日志**

运行 `docker compose logs --no-color cpa`。

预期：没有 `failed to load config`、`plugin load failed` 或 ABI 不匹配错误，并出现服务监听 `8317` 的信息。

- [ ] **步骤 2：验证 API 认证边界**

运行 `curl --fail-with-body --silent http://127.0.0.1:8317/v1/models`。

预期：请求因缺少 API Key 返回认证错误，证明服务可达且没有匿名开放。

- [ ] **步骤 3：验证 Management API 与插件路由**

从 `config.local.yaml` 读取 Management Key 到 shell 局部变量，使用 `Authorization: Bearer` 请求 `/v0/management/plugins` 和 `/v0/management/plugins/request-audit/records?limit=1&offset=0`。

预期：插件列表或审计路由返回成功 JSON；审计记录可以为空，但不能是 404 或插件加载错误。

- [ ] **步骤 4：验证监听范围和数据库**

运行 `docker compose port cpa 8317`，预期输出以 `127.0.0.1:` 开头。检查 `data/request-audit.db`；若插件只在首个可审计请求后创建文件，则以插件管理路由成功作为初始化证据，并在 README 中说明数据库创建时机。

- [ ] **步骤 5：补充 README**

记录以下可复制命令：

```bash
docker compose up -d cpa
docker compose ps
docker compose logs -f cpa
docker compose down
docker compose run --rm plugin-builder
docker compose restart cpa
```

同时说明访问地址为 `http://127.0.0.1:8317`、真实密钥位于 `config.local.yaml`、审计内容为明文，以及后续登录上游账号需要按对应 CPA OAuth 流程执行。

- [ ] **步骤 6：执行最终验证**

运行：

```bash
docker compose config --quiet
git diff --check
git status --short
```

预期：Compose 配置与 Git diff 均通过；Git 状态只显示本次计划内的 README 变更及原有未跟踪源文件，不显示 `config.local.yaml`、认证、日志、插件或数据库。

- [ ] **步骤 7：提交文档**

```bash
git add README.md
git commit -m "docs: 添加 CPA Docker 使用说明"
```

