# CPA Request Audit Plugin API

## Webhook Payload

每次请求结束后，插件会向所有启用的 webhook 地址发送：

```json
{
  "event": "request.completed",
  "event_id": "audit_xxx",
  "created_at": "2026-07-22T12:00:00Z",
  "data": {
    "id": "audit_xxx",
    "status": "completed",
    "source_format": "chat-completions",
    "to_format": "codex",
    "provider": "codex",
    "model": "gpt-5.5",
    "requested_model": "gpt-5.5",
    "stream": false,
    "api_key": "sk-...",
    "request_headers": {},
    "response_headers": {},
    "request_body": "base64 in JSON encoding",
    "upstream_request": "base64 in JSON encoding",
    "response_body": "base64 in JSON encoding",
    "usage": {
      "input_tokens": 1,
      "output_tokens": 2,
      "reasoning_tokens": 0,
      "cached_tokens": 0,
      "total_tokens": 3
    }
  }
}
```

Go 的 JSON 编码会把 `[]byte` 字段编码为 base64。SQLite 中保存的是原始 BLOB，不是 base64。

## Signature

如果 webhook 配置了 `secret`，插件会发送：

- `X-CPA-Audit-Signature: sha256=<hex-hmac>`
- `X-CPA-Audit-Timestamp: <unix-seconds>`

签名内容是完整 HTTP body。

## Management APIs

### List Records

`GET /v0/management/plugins/request-audit/records?limit=50&offset=0`

轻量列表可加 `summary=1`，返回记录摘要但不返回 `request_body`、`upstream_request`、`response_body`：

`GET /v0/management/plugins/request-audit/records?summary=1&limit=50&offset=0`

### Get One Record

`GET /v0/management/plugins/request-audit/record?id=<event_id>`

## Web UI

插件会在 CPA Management Center 增加 `Request Audit` 菜单入口，对应资源页：

`/v0/resource/plugins/request-audit/request-audit`

页面功能：

- 输入 Management Key 后查看记录。
- 支持刷新、分页、关键词筛选、模型筛选、成功/失败筛选。
- 列表只加载摘要，点击记录后再加载完整请求和响应。
- `request_body`、`upstream_request`、`response_body` 会自动从 base64 解码并尽量格式化 JSON。
- 支持复制完整记录 JSON 或复制单个正文区块。

### Delete Records

`DELETE /v0/management/plugins/request-audit/records`

### List Webhooks

`GET /v0/management/plugins/request-audit/webhooks`

### Replace Webhooks

`PUT /v0/management/plugins/request-audit/webhooks`

```json
{
  "webhooks": [
    {
      "name": "billing-system",
      "url": "https://example.com/webhook",
      "enabled": true,
      "secret": "change-me",
      "headers": {
        "X-App": "YiSuoCPA"
      }
    }
  ]
}
```

### Test One Webhook

`POST /v0/management/plugins/request-audit/webhooks/test`

```json
{
  "name": "test",
  "url": "https://example.com/webhook",
  "enabled": true,
  "secret": "change-me"
}
```
