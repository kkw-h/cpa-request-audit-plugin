# Anthropic Token 统计与 Failure 显示修复设计

## 目标

修复 Anthropic/Claude 上游响应包含 usage 但审计记录显示 0 Token 的问题，并将 HTML 实体编码的 Failure 内容反转义、格式化为可读 JSON。

## 根因

响应回退解析目前只识别 OpenAI 的 `prompt_tokens`、`completion_tokens` 和 `total_tokens`。Anthropic 使用 `input_tokens`、`output_tokens`、`cache_creation_input_tokens` 和 `cache_read_input_tokens`，因此回退解析得到全零。后续 CPA `UsageRecord` 还会整体替换已解析的 usage，全零记录可能覆盖非零结果。

Failure 页面当前直接对原始字符串做 HTML 安全转义，不会先解码已有的 `&#34;` 等实体，也不会尝试格式化 JSON。

## 设计

usage 回退解析同时接受 OpenAI 和 Anthropic 字段。Anthropic 总量在没有明确 `total_tokens` 时按 `input_tokens + output_tokens + cache_creation_input_tokens + cache_read_input_tokens` 计算。缓存创建和缓存读取分别保存到现有字段。

CPA `UsageRecord` 与响应回退结果按字段合并：宿主提供非零值时优先使用；宿主字段为零时保留响应中已解析的非零值，避免信息倒退。

Failure 显示新增纯前端格式化函数：先用浏览器 DOM 解码 HTML 实体，再尝试 JSON 解析和缩进；无法解析 JSON 时显示反转义后的原文。最终内容仍经过现有 `esc()` 输出，保持 XSS 防护。

## 测试

- 使用用户提供的 Claude 响应验证输入 663、输出 27、缓存创建 1902、缓存读取 0、总量 2592。
- 保留现有 OpenAI usage 测试，防止兼容性回归。
- 验证全零宿主 usage 不覆盖已有非零值，非零宿主值可以覆盖对应字段。
- 验证 Web UI 源码包含 Failure 反转义与 JSON 格式化调用。
- 容器内运行 Go 测试并重新构建 Linux ARM64 插件，重启 CPA 后验证插件注册状态。

