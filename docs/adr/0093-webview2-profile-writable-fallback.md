# ADR 0093：隔离 WebView2 用户数据目录的可写回退

- 状态：已被 [ADR 0094](0094-shared-webview2-browser-process.md) 取代（每视图独立目录改为共享目录）；可写回退策略仍适用于共享 UserDataFolder
- 日期：2026-12-05
- 关联：[ADR 0092](0092-plugin-center-writable-scratch-fallback.md)、[ADR 0055](0055-webview2-isolated-plugin-content.md)、[ADR 0083](0083-webview2-warm-controller.md)

## 背景

受限终端中的开发实例打开插件界面时报“无法准备隔离 WebView2，请检查运行时版本”。实际原因不是运行时版本：`createWebviewProfileFolder` 先尝试 `%LOCALAPPDATA%\Sinan\webview2`，再回退 `%TEMP%`；该实例两处都不可写，创建用户数据目录失败后 `fail()` 统一返回了面向运行时版本的提示，掩盖了真实原因。这与 [ADR 0092](0092-plugin-center-writable-scratch-fallback.md) 记录的受限上下文相同：插件根目录可写，系统缓存与临时目录不可写。

## 决策

- 宿主在创建任何嵌入式视图之前调用 `uihost.SetWebviewProfileBase(<插件根>/.sinan-state/webview2)`，提供宿主拥有的可写回退位置；`apps/desktop` 在取得 `kernel.Manager` 后设置。
- 每视图用户数据目录的选择顺序改为：用户缓存目录 → 宿主提供的可写位置 → 系统临时目录。任一位置无法 `MkdirAll` 或创建临时目录即尝试下一个。
- 目录仍为每个 WebView2 控制器唯一，随会话关闭尽力清理；独立 Environment、InPrivate Profile、资源映射与撤销边界不变。
- `fail()` 区分预就绪失败原因：用户数据目录创建失败时返回“无法创建隔离 WebView2 用户数据目录”；其余失败仍提示检查运行时版本。
- 正常环境中用户缓存可写，行为与之前一致；该改动只影响目录选择与错误文案，不改变协议、SDK、插件清单或发布格式。

## 验证与边界

Windows amd64 本机通过 `go build ./...`、`go vet`（`internal/plugin/uihost`、`apps/desktop`）与 `internal/plugin/uihost` 全量无界面测试。新增用例覆盖：用户缓存优先、缓存不可写时回退宿主位置、全部位置不可写时返回错误。

回退只解决“插件根目录可写、系统缓存/临时目录不可写”的情形；若连插件根目录也不可写，创建仍会失败并给出明确原因。这不改变沙箱/权限边界。受限终端中真实启动开发实例并打开插件界面的实机复验仍待完成，未运行桌面 UI 回归。
