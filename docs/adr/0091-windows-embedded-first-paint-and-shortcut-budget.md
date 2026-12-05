# ADR 0091：Windows 插件 UI 首屏与快捷键打开预算

- 状态：已实现，Windows 实机耗时与视觉验证待完成
- 日期：2026-11-18
- 关联：[ADR 0055](0055-webview2-isolated-plugin-content.md)、[ADR 0083](0083-webview2-warm-controller.md)、[ADR 0057](0057-configurable-plugin-shortcuts.md)

## 背景

用户实测已发行的 v0.7.0 反馈两点：打开插件时首屏慢且会白一下才出内容；用全局热键唤起剪贴板插件时偶发加载不出来。对照代码，预热控制器（ADR 0083）只预热了独立 Environment 与 Controller 的创建，并未预热渲染进程；每个视图依旧使用全新 UserDataFolder、InPrivate Profile 与 `no-store` 资源，浏览器与文档都是冷的。此外控制器从未设置 `DefaultBackgroundColor`，默认白底会在 `Show()` 后才合成第一帧，形成白闪。

快捷键打开走的是 `openShortcutCommand`，它为整个打开流程固定了 4 秒预算；而 `openEmbeddedPrepared` 内部的 20 秒 `EmbeddedLoadTimeout` 是从这个 4 秒上下文派生的，因此快捷键打开实际只有 4 秒，冷启动 WebView2 常超时，表现为“偶发打不开”。从搜索打开走的是 RPC 上下文，能拿到完整 20 秒，只有热键路径受影响。

## 决策

- **快捷键打开复用冷启动预算**：`openShortcutCommand` 的上下文超时改为 `uihost.EmbeddedLoadTimeout`（Windows 20 秒，其他平台沿用各自常量），与搜索打开一致；超时后仍返回原有失败提示。
- **主题背景色**：控制器创建后通过 `ICoreWebView2Controller2.put_DefaultBackgroundColor`（IID `c979903e-d4ca-4228-92eb-47ee3fa96eab`，vtable 槽 27）设置当前主题背景色。`system` 模式按 `platform.SystemDark()` 解析；`COREWEBVIEW2_COLOR{A,R,G,B}` 按 32 位结构打包为 `A | R<<8 | G<<16 | B<<24`。接口缺失或调用失败视为纯装饰失败，不阻断视图，保留引擎默认。主题变化时刷新背景。
- **预热渲染进程**：预热槽在被接管前以 `NavigateToString` 加载一个空白文档，提前拉起 renderer 与 GPU 进程；接管时仍先执行 `setup()` 安装资源拦截、导航与消息策略，再导航真实插件页。未接管的空实例失败时按既有路径回收并补位。
- **收敛监控重排**：监控循环的 `resize` 改为仅在尺寸、DPI 或可见性变化时执行 `SetWindowPos` 与 Bounds 写入；每次 tick 仍调用 `NotifyParentWindowPositionChanged`，保留父窗口移动/拆出后的命中测试正确性。`Show`、拆出与初次 `setup` 仍强制一次完整布局。

## 验证与边界

本机 Windows amd64 通过 `go build ./...`、`go vet`（`internal/plugin/uihost`、`apps/desktop`）与目标包无界面测试；新增主题背景色打包与非法 token 回退的单元测试。预热空白页的实际渲染耗时收益、白闪消失、热键打开不再超时、拖拽与多 DPI 命中测试仍需 Windows 实机验收；交叉编译与无窗口测试不能替代实机。

这些改动仅落在 Windows 嵌入式承载（`embedded_windows.go`），macOS/Linux 与独立 UI 客体不涉及原生行为变化，无需联动协议、SDK、插件清单或另两个插件仓库。预热空白页是否真实复用同一 renderer 取决于引擎的 SiteInstance 复用策略，仍需实机测量确认；若不命中，也不影响既有正确性。

## 相关

[ADR 0083](0083-webview2-warm-controller.md) 记录预热控制器与每会话独立 Profile 的基础决策；本 ADR 只调整首屏呈现、渲染预热与快捷键打开预算，不改变隔离与撤销边界。
