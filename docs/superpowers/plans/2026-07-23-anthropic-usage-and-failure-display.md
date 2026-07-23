# Anthropic Token 统计与 Failure 显示修复实现计划

> **面向 AI 代理的工作者：** 必需子技能：使用 superpowers:subagent-driven-development（推荐）或 superpowers:executing-plans 逐任务实现此计划。步骤使用复选框（`- [ ]`）语法来跟踪进度。

**目标：** 正确记录 Anthropic usage，防止零值覆盖，并让 Failure 显示为反转义后的可读 JSON。

**架构：** 扩展 Go 响应 usage 解析器以兼容 OpenAI 与 Anthropic 字段，通过非零字段合并宿主 usage；Web UI 在安全转义输出前解码 HTML 实体并格式化 JSON。

**技术栈：** Go 1.26、CLIProxyAPI v7 插件 API、原生 JavaScript、Docker

---

### 任务 1：Anthropic usage 回归测试与解析

**文件：**
- 修改：`main_test.go`
- 修改：`main.go`

- [ ] 将用户提供的 Claude usage 写成失败测试，断言输入 663、输出 27、缓存创建 1902、缓存读取 0、总量 2592。
- [ ] 在 Docker Go 1.26 环境运行测试，确认因字段未识别而失败。
- [ ] 扩展 `fillUsageFromResponse`，同时解析 OpenAI 与 Anthropic 字段，并在缺少明确总量时计算总量。
- [ ] 运行全部 Go 测试，确认 OpenAI 与 Anthropic 用例通过。

### 任务 2：防止全零 UsageRecord 覆盖

**文件：**
- 修改：`main_test.go`
- 修改：`main.go`

- [ ] 添加失败测试：全零宿主 usage 保留已有值，非零字段覆盖对应值。
- [ ] 提取按字段非零合并函数，并在 `handleUsage` 使用。
- [ ] 运行全部 Go 测试。

### 任务 3：Failure 反转义显示

**文件：**
- 修改：`main.go`
- 修改：`main_test.go`

- [ ] 添加失败测试，检查管理页面源码将 Failure 传给专用格式化函数。
- [ ] 实现浏览器端 HTML 实体解码和 JSON 格式化函数，最终继续通过 `esc()` 输出。
- [ ] 运行全部 Go 测试。

### 任务 4：重建、验证、发布

**文件：**
- 修改：`README.md`
- 修改：`registry.json`

- [ ] 更新 token 统计口径文档和插件版本。
- [ ] 容器内测试并构建 Linux ARM64 插件，重启 CPA。
- [ ] 验证插件注册、管理接口和本地页面资源。
- [ ] 提交代码并推送 `main`。
- [ ] 发布带校验文件的新版 Release，并验证第三方插件商店显示可更新。
