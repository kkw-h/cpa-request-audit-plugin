# 本地 Docker 安装 CPA 与请求审计插件设计

## 目标

在 Apple Silicon macOS 上通过 Docker Desktop 本地运行 CLIProxyAPI（CPA），同时加载本仓库的 `request-audit` 动态插件。安装结果必须可重复启动，认证、日志和审计数据库必须持久化到仓库内的本地目录。

## 范围

本次包含：

- 使用官方 CPA 容器镜像运行服务。
- 在 Linux ARM64 构建环境中编译本仓库的 Go 动态插件。
- 使用 Docker Compose 编排插件构建和 CPA 服务启动。
- 创建最小可用的本地配置。
- 验证 CPA 服务、Management API 和插件加载状态。

本次不包含：

- 登录 Codex、Claude、Gemini 等上游模型账号。
- 配置外部 webhook 接收端。
- 将 CPA 或 Management API 暴露到局域网或公网。

## 方案选择

采用“容器内编译插件 + 官方 CPA 镜像运行”的方案。

插件通过 Go 1.26 Linux 构建镜像编译为 `request-audit.so`，避免 macOS 本机构建产物与 Linux 容器 ABI 不兼容。CPA 使用官方 `eceasy/cli-proxy-api:latest` 镜像，避免维护完整宿主构建链。

未采用本机交叉编译，因为 CGO 和 `c-shared` 的跨系统编译容易出现工具链与 ABI 问题。未采用从源码构建完整 CPA，因为本地安装不需要修改宿主，额外构建时间和维护成本没有收益。

## 组件与文件

- 插件构建文件：定义 Go 1.26、CGO 和 Linux 编译过程，将产物写入共享的插件目录。
- Compose 文件：定义一次性插件构建服务与长期运行的 CPA 服务，并建立启动依赖。
- CPA 配置文件：启用本地 API、Management API 和 `request-audit` 插件。
- 本地持久化目录：
  - `auths/`：CPA 上游账号认证文件。
  - `logs/`：CPA 日志。
  - `plugins/`：Linux ARM64 插件产物。
  - `data/`：SQLite 审计数据库。

运行时数据目录加入 Git 忽略规则，避免认证材料、日志和明文审计内容被提交。

## 网络与安全

CPA 容器端口 `8317` 仅绑定到宿主机 `127.0.0.1`。OAuth 回调端口只有在登录流程确实需要时才增加；初始安装不额外开放。

配置使用独立的本地 API Key 与 Management API 密钥。密钥不使用仓库 README 中的示例值。若配置文件需要保留在工作区，则真实密钥存放在不纳入版本控制的本地配置中，并提供可提交的示例配置。

`request-audit` 会完整、明文保存请求、响应和 headers。数据库只保存在本机 `data/` 目录，不配置外部 webhook，也不暴露 Management API 到远程网络。

## 启动和数据流

1. Docker Compose 启动一次性插件构建服务。
2. 构建服务下载 Go 依赖，在 Linux ARM64 环境生成动态库并放入挂载的插件目录。
3. 插件构建成功后，Compose 启动 CPA 容器。
4. CPA 读取挂载的配置和认证目录，扫描插件目录并加载 `request-audit.so`。
5. API 请求经过 CPA 时，插件聚合请求、响应、token 和延迟信息并写入 SQLite。
6. 用户通过带 Management Key 的本地 Management API 查询插件和审计记录。

插件编译失败时 CPA 不应启动，避免产生“服务可用但审计未生效”的假成功状态。CPA 启动失败时保留容器日志供诊断。

## 验证标准

安装成功必须同时满足：

- Docker Desktop 引擎可用。
- 插件构建服务成功退出，并生成 Linux ARM64 的 `request-audit.so`。
- CPA 容器保持运行，端口只监听 `127.0.0.1:8317`。
- CPA 日志没有插件加载错误。
- 使用 Management Key 可以访问本地 Management API。
- Management API 能确认 `request-audit` 插件已注册或其管理路由可访问。
- SQLite 数据目录可写，并在插件初始化或首次请求后生成数据库文件。

由于本次不执行上游账号登录，没有可用模型属于预期状态，不影响安装验收。

## 运维方式

日常操作统一使用 Docker Compose：启动、停止、查看状态和查看日志。修改插件源码后重新运行插件构建并重启 CPA。升级 CPA 时拉取官方最新镜像，再执行同一套验证。

