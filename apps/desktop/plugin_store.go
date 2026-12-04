package main

import (
	"context"
	"errors"
	"github.com/wailsapp/wails/v3/pkg/application"
	"os"
	"path/filepath"
	"sinan/internal/kernel"
	"sinan/internal/plugin/ghmirror"
	"sinan/plugins/system-plugin-manager/catalog"
)

// storeMirrorConfig reads the plugin center's GitHub mirror preference. Missing
// or unreadable settings fall back to the default "auto" behaviour.
func (h *HostService) storeMirrorConfig() ghmirror.Config {
	snapshot, err := h.manager.PluginSettings("system.plugin-manager")
	if err != nil {
		return ghmirror.Config{Mode: "auto"}
	}
	return ghmirror.FromSettings(snapshot.Values)
}

func (h *HostService) pluginStore() (*catalog.Service, error) {
	h.storeMu.Lock()
	defer h.storeMu.Unlock()
	if h.store == nil {
		cacheDir := ""
		if root, err := os.UserCacheDir(); err == nil && root != "" {
			cacheDir = filepath.Join(root, "Sinan", "plugin-store")
		}
		// A confined dev instance may be unable to write %LOCALAPPDATA%. Fall
		// back to host-owned scratch under the writable plugin root instead of
		// failing every store download.
		cacheDir = writableScratchDir(cacheDir, filepath.Join(h.manager.Root(), ".sinan-state", "plugin-store"))
		if cacheDir == "" {
			return nil, errors.New("无法确定商店缓存目录")
		}
		h.store = catalog.NewService(h.manager, cacheDir)
	}
	h.store.SetMirrorConfig(h.storeMirrorConfig())
	return h.store, nil
}

// scratchDir returns a writable host-owned scratch directory (workspace-based
// plugin state), for confined instances that cannot write %TEMP%.
func (h *HostService) scratchDir() string {
	return writableScratchDir(filepath.Join(h.manager.Root(), ".sinan-state", "tmp"))
}

// writableScratchDir returns the first candidate directory that exists (or can
// be created) and accepts a temporary entry, or "" when none can be written.
func writableScratchDir(candidates ...string) string {
	for _, dir := range candidates {
		if dir == "" || os.MkdirAll(dir, 0o700) != nil {
			continue
		}
		probe, err := os.MkdirTemp(dir, "probe-")
		if err != nil {
			continue
		}
		_ = os.RemoveAll(probe)
		return dir
	}
	return ""
}
func (h *HostService) StoreCatalog(ctx context.Context, refresh bool) (catalog.View, error) {
	service, err := h.pluginStore()
	if err != nil {
		return catalog.View{}, err
	}
	return service.Load(ctx, refresh)
}
func (h *HostService) StorePreview(ctx context.Context, id, version, revision string) (catalog.Preview, error) {
	service, err := h.pluginStore()
	if err != nil {
		return catalog.Preview{}, err
	}
	return service.Prepare(ctx, id, version, revision)
}
func (h *HostService) StoreApply(ctx context.Context, ticket string, trustNative bool) (kernel.PluginInfo, error) {
	service, err := h.pluginStore()
	if err != nil {
		return kernel.PluginInfo{}, err
	}
	h.cancelSearch()
	defer h.cancelSearch()
	result, err := service.Apply(ctx, ticket, trustNative)
	if err == nil && h.launcher != nil {
		h.launcher.closePlugin(result.ID)
	}
	return result, err
}
func (h *HostService) StoreCancel(ticket string) {
	h.storeMu.Lock()
	service := h.store
	h.storeMu.Unlock()
	if service != nil {
		service.Cancel(ticket)
	}
}
func (h *HostService) closePluginStore() {
	h.storeMu.Lock()
	service := h.store
	h.storeMu.Unlock()
	if service != nil {
		service.Close()
	}
}

// StoreInstall submits work owned by the host, independent of WebView requests.
func (h *HostService) StoreInstall(id, version, revision string) (catalog.InstallTask, error) {
	service, err := h.pluginStore()
	if err != nil {
		return catalog.InstallTask{}, err
	}
	return service.StartInstall(id, version, revision, func(result kernel.PluginInfo) {
		h.cancelSearch()
		if h.launcher != nil {
			application.InvokeAsync(func() { h.launcher.closePlugin(result.ID) })
		}
	})
}
func (h *HostService) StoreInstallTasks() ([]catalog.InstallTask, error) {
	service, err := h.pluginStore()
	if err != nil {
		return nil, err
	}
	return service.InstallTasks(), nil
}
func (h *HostService) StoreCancelInstall(id string) error {
	service, err := h.pluginStore()
	if err != nil {
		return err
	}
	return service.CancelInstall(id)
}
