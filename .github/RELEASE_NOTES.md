## What's Changed

### Security & Bug Fixes
- **上游 MCP 重连后重新校验路由、配置代际与工具策略** (`f053fc8`, fixes #6)：
  - 为上游连接管理器新增连接配置代际号（`connGen`）与连接参数比对（`sameConnectionConfig`），当并发重载修改端点/命令或禁用/删除上游时，自动丢弃并关闭陈旧连接，防止覆盖最新状态或向旧端点调度。
  - `CallTool` 自动重连后通过 `resolveToolRouteLocked` 重新按前缀解析目标、校验启用状态与 `DisabledTools` 策略，并刷新 `TimeoutMs`。
  - 新增 `TestCallToolRevalidatesAfterReconnect` 回归测试，覆盖重连期间禁用工具、修改前缀、切换端点与更新超时等并发场景。
- **修正 `localmcp_info` 混合操作工具的默认注解** (`f053fc8`, fixes #5)：
  - 将包含 `reload` / `apply` 变更操作的 `localmcp_info` 由 `ReadOnly: true` 调整为与其他混合工具一致的保守注解 `Destructive: true`，避免客户端在默认注解模式下将其展示为只读工具。
  - 新增 `TestLocalMCPInfoConservativeAnnotations` 回归测试。

**Full Changelog**: https://github.com/x500x/local-mcp-go/compare/v0.2.48-go...v0.2.49-go
