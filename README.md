# CPA Request Audit Plugin

CLIProxyAPI 原生插件：记录每次用户请求和大模型响应，明文保存到 SQLite，并在请求结束后向多个回调地址推送完整事件。

## 能力

- 保存用户请求体、上游请求体、大模型响应体、请求/响应 headers。
- 保存 token、延迟、TTFT、provider、model、账号、失败信息。
- 支持非流式响应和流式响应 chunk 聚合。
- SQLite 本地持久化。
- 支持多个 webhook 回调地址、超时、重试、HMAC 签名。
- 提供 Management API 查询记录和管理 webhook。
- 在 CPA Management Center 增加 `Request Audit` 页面，方便查看、筛选和复制完整请求/响应。

## 重要安全说明

当前版本按需求 **不做脱敏、不加密、不截断**，请求和响应内容会完整明文保存。请只在可信环境使用，并限制 CLIProxyAPI Management API 访问范围。

## 配置示例

```yaml
plugins:
  enabled: true
  configs:
    request-audit:
      enabled: true
      database_path: "./request-audit.db"
      webhook_timeout_ms: 5000
      webhook_max_retries: 2
      webhooks:
        - name: "billing-system"
          url: "https://example.com/cpa/webhook"
          enabled: true
          secret: "change-me"
          headers:
            X-App: "YiSuoCPA"
```

## Management API

所有 `/v0/management/...` 接口都需要 CLIProxyAPI management key。

- `GET /v0/management/plugins/request-audit/records?limit=50&offset=0`
- `GET /v0/management/plugins/request-audit/records?summary=1&limit=50&offset=0`
- `GET /v0/management/plugins/request-audit/record?id=<event_id>`
- `DELETE /v0/management/plugins/request-audit/records`
- `GET /v0/management/plugins/request-audit/webhooks`
- `PUT /v0/management/plugins/request-audit/webhooks`
- `POST /v0/management/plugins/request-audit/webhooks/test`

## Web UI

启用插件后，CPA 管理中心会出现 `Request Audit` 菜单。页面需要输入 Management Key 才会读取记录。

页面能力：

- 分页查看请求审计记录。
- 按关键词、模型、成功/失败状态筛选。
- 点击单条记录查看完整请求、上游请求、大模型响应、headers、usage。
- 自动解码 JSON 返回里的 base64 body，并尽量格式化 JSON。
- 支持复制单个区块或完整记录 JSON。
- Failure 内容会先反转义 HTML 实体，再尽量格式化为可读 JSON。

## Token 统计口径

插件优先记录 CPA 宿主提供的 usage；宿主没有提供非零值时，从非流式上游响应回退解析。

- OpenAI：`prompt_tokens`、`completion_tokens`、`total_tokens`。
- Anthropic：`input_tokens`、`output_tokens`、`cache_creation_input_tokens`、`cache_read_input_tokens`。
- Grok/Responses SSE：从 `response.completed` 的 `response.usage` 读取输入、输出、缓存、推理和总 Token。
- Gemini：`usageMetadata.promptTokenCount`、`candidatesTokenCount`、`cachedContentTokenCount`、`thoughtsTokenCount`、`totalTokenCount`。
- Bedrock Converse：`inputTokens`、`outputTokens`、`totalTokens`。
- Ollama：普通 JSON 或 NDJSON 流中的 `prompt_eval_count`、`eval_count`。
- Cohere：`meta.billed_units.input_tokens`、`output_tokens`。
- Anthropic 响应没有 `total_tokens` 时，总量按输入、输出、缓存创建和缓存读取之和计算。
- CPA 后续提供的全零 usage 不会覆盖已经从响应解析出的非零统计。

## 构建

```bash
go mod tidy
go build -buildmode=c-shared -o dist/request-audit.so .
```

把生成的 `.so` 放到 CLIProxyAPI 的 `plugins/<os>/<arch>/` 下，并在配置里启用。

## 使用 Docker 在本机运行 CPA

本项目的 Compose 配置会在 Linux ARM64 容器内编译插件，然后启动官方 CPA 镜像。服务只监听本机：

```text
http://127.0.0.1:8317
```

### Docker 命令准备

如果终端提示找不到 `docker`，Docker Desktop 已安装但命令行目录尚未加入 PATH。当前终端执行：

```bash
export PATH="/Applications/Docker.app/Contents/Resources/bin:$PATH"
```

也可以在 Docker Desktop 设置中启用命令行工具链接。

### 日常操作

启动 CPA：

```bash
docker compose up -d cpa
```

查看状态和日志：

```bash
docker compose ps
docker compose logs -f cpa
```

停止 CPA：

```bash
docker compose down
```

插件源码变更后重新构建并重启：

```bash
docker compose run --rm --build plugin-builder
docker compose restart cpa
```

### 本地配置与数据

- 实际 API Key 和 Management Key 位于不纳入 Git 的 `config.local.yaml`。
- 上游账号认证文件保存在 `auths/`。
- CPA 日志保存在 `logs/`。
- 插件文件保存在 `plugins/linux/arm64/`。
- 明文审计数据库保存在 `data/request-audit.db`。

查询插件状态时，将配置中的 Management Key 作为 Bearer Token：

```bash
curl -H "Authorization: Bearer <Management Key>" \
  http://127.0.0.1:8317/v0/management/plugins
```

首次安装不会登录 Codex、Claude 或 Gemini 等上游账号。需要模型服务时，再按 CPA 对应供应商的 OAuth 登录流程添加认证；OAuth 回调端口需按所选供应商补充到 `compose.yaml`。

> **安全提醒：** `request-audit` 不脱敏、不加密、不截断，完整请求、响应和 headers 会明文写入 SQLite。不要把 `config.local.yaml`、`auths/` 或 `data/` 提交到 Git，也不要把 8317 端口映射到公网。

## 第三方插件源

将下面的 registry URL 添加到 CPA 配置：

```yaml
plugins:
  enabled: true
  store-sources:
    - "https://raw.githubusercontent.com/kkw-h/cpa-request-audit-plugin/main/registry.json"
```

保存配置后，可在 CPA Management Center 的插件商店中安装 `request-audit`。当前 Release 提供 Linux ARM64 和 Linux AMD64 资产，适用于相应架构的 Docker/Linux CPA。
