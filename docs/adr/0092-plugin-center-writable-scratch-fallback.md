# ADR 0092：插件中心临时/缓存目录的可写回退

- 状态：已实现；受限终端实机复验待完成
- 日期：2026-12-04
- 关联：[ADR 0072](0072-background-plugin-installation.md)、[ADR 0041](0041-builtin-plugin-store.md)

## 背景

用 `scripts/dev.cmd` 启动的开发实例在插件中心安装商店插件时报“无法创建下载目录”，启动时还报“无法准备插件中心迁移”。两处都是 `os.MkdirTemp` 失败：迁移使用默认临时目录（`%TEMP%`），商店下载使用 `%LOCALAPPDATA%\Sinan\plugin-store`。磁盘充足，写入插件根目录（`.sinan-dev\plugins`）正常；本机还观察到 `%LOCALAPPDATA%\Sinan` 上存在只读的沙箱账户授权（`CodexSandboxUsers: ReadAndExecute`）。这说明该开发实例可能运行在**只能写工作区、写不了 `%TEMP%`/`%LOCALAPPDATA%` 的受限上下文**，而非无约束终端。

## 决策

宿主把插件中心所需的临时/缓存目录做成“优先系统位置、不可写时回退到插件根目录”的策略：

- `kernel.Manager` 暴露只读的 `Root()`，供宿主定位可写的插件根目录。
- 商店缓存目录：优先 `os.UserCacheDir()/Sinan/plugin-store`；`MkdirAll` 且 `MkdirTemp` 探测失败时，回退到 `<插件根>/.sinan-state/plugin-store`。见 `apps/desktop/plugin_store.go` 的 `writableScratchDir`。
- 插件中心迁移工作目录：优先 `os.MkdirTemp("", "sinan-plugin-center-")`；失败时回退到 `<插件根>/.sinan-state/tmp`（通过 `MigrationBackend` 的可选 `Root()` 能力）。见 `plugins/system-plugin-manager/migration.go` 的 `migrationWorkDir`。
- 本地 ZIP 暂存：`StageLocalIn(source, base)` 优先在传入的可写 `base` 下建暂存目录，失败再回退系统临时目录；宿主传入 `<插件根>/.sinan-state/tmp`。原有 `StageLocal(source)` 保持兼容。

正常（非受限）环境下仍使用系统缓存与临时目录，行为不变；仅在不可写时回退，不影响协议、SDK、插件清单或发布格式。

## 验证与边界

本机 Windows amd64 通过 `go build ./...`、`go vet`（受影响包）与以下定向回归：

- `TestWritableScratchDir*`、`TestPluginStoreCacheFallsBackToPluginRoot`（`apps/desktop`）覆盖候选目录探测与商店缓存回退。
- `TestMigrationWorkDir*`、`TestMigrationFallsBackWhenSystemTempUnavailable`（`plugins/system-plugin-manager`）覆盖迁移工作目录及系统临时目录不可写时的完整迁移。
- `TestLocalStageUsesWritableBaseAndFallsBack`（`internal/plugin/distribution`）覆盖本地 ZIP 暂存的基目录选择与系统临时目录回退。

既有 Windows 环境限制导致的失败（无 POSIX 可执行位、符号链接、缺少 Python）在未改动的 HEAD 上有相同的失败集合。在真实受限终端中启动开发实例、执行商店下载与本地 ZIP 安装的实机复验仍待完成。

回退只解决“能写插件根目录、不能写系统临时/缓存目录”的情形；若进程连插件根目录也不可写，仍会明确失败。这不改变任何沙箱/权限边界，也不尝试绕过系统限制。
