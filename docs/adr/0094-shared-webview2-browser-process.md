# ADR 0094：共享 WebView2 浏览器进程

- 状态：已实现；Windows 实机耗时与行为验证待完成
- 日期：2026-12-05
- 关联：[ADR 0055](0055-webview2-isolated-plugin-content.md)、[ADR 0083](0083-webview2-warm-controller.md)、[ADR 0091](0091-windows-embedded-first-paint-and-shortcut-budget.md)、[ADR 0093](0093-webview2-profile-writable-fallback.md)

## 背景

用户反馈 Windows 插件 WebView 打开整体偏慢，修复快慢交替后仍慢。分阶段实测（Windows amd64，同一台机器）：

- 新 Environment 上新建控制器：进程内首次约 5.4 秒，后续约 0.42 秒；
- 复用同一 Environment 新建控制器：约 74 毫秒；
- 宿主侧打开会话（包指纹校验与 UI 资源快照）：2–5 毫秒；
- 空白页导航：约 90–220 毫秒。

固定开销集中在每个视图独立 UserDataFolder 带来的 WebView2 浏览器进程冷启动。ADR 0055 为隔离选择了每视图独立 Environment，代价是每次打开都重新启动浏览器进程。

## 决策

- 每个应用实例只创建一个 WebView2 Environment 与浏览器进程，所有嵌入式插件视图共享。UserDataFolder 由宿主提供：优先用户缓存 `Sinan/webview2-<8 位实例摘要>`，不可写时回退 `<插件根>/.sinan-state/webview2`；宿主位置不可写时不再退回共享缓存路径，避免日常与开发实例争用同一 UDF，最后回退系统临时目录。摘要按插件根区分实例，两者可同时运行。
- 环境创建沿用 20 秒预算；回调丢失时重置并允许下次打开重试，迟到回调释放自身引用后忽略。
- 每个视图仍通过 `CreateCoreWebView2ControllerWithOptions` 使用唯一 `ProfileName` 和 `IsInPrivateModeEnabled=true`，Cookie、存储与缓存按 Profile 隔离；不再为每视图创建独立 UDF。
- 保留独占 UserDataFolder 访问与预热控制器。共享环境后，预热补位只需创建控制器（约 74 毫秒）；空白页预加载、主题背景色与快捷键打开预算沿用 ADR 0091。
- 宿主不再删除每视图目录；共享 UDF 由 WebView2 管理，InPrivate 会话数据可能残留，不宣称自动清扫。
- 失败语义：共享环境创建失败时，排队视图返回“无法准备隔离 WebView2，请检查运行时版本”；目录不可写时返回“无法创建隔离 WebView2 用户数据目录”。

## 影响

- 数据隔离：每视图独立 InPrivate Profile，不共享 Cookie、存储与缓存；同一 UDF 的磁盘元数据可能短暂共存。
- 故障隔离：浏览器进程崩溃会同时终止所有打开的插件视图；渲染进程崩溃仍按每视图 `ProcessFailed` 回收。Shell、内核与其他插件不受影响。
- 资源：一个浏览器进程加每视图渲染进程，通常低于每视图各一个浏览器进程。
- 启动：共享 UDF 保持独占访问；同一实例被重复启动时，后启动的进程无法创建环境并明确报错，不再像每视图独立目录那样各自可用。
- 不改变 UI 桥、资源映射、撤销、权限与发布格式；仍不声称操作系统沙箱。

## 验证与边界

Windows amd64 通过 `go build ./...`、`go vet` 以及 `internal/plugin/uihost`、`apps/desktop` 目标包测试；新增用例覆盖共享 UDF 位置选择、日常与开发实例分离、缓存不可写回退与 Profile 名称唯一性。分阶段耗时来自无可见窗口的探针；真实开发实例中的首屏耗时、白闪、焦点、输入法与多 DPI 行为仍待实机复验。macOS/Linux 不涉及嵌入式 WebView2，不受影响。

本决策由 [ADR 0055](0055-webview2-isolated-plugin-content.md) 的每视图独立 Environment 调整而来；隔离、撤销与不注入可信页面的边界仍以 ADR 0055 为准。
