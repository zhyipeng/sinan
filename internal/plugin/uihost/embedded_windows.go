//go:build windows && (amd64 || arm64) && !native_webview2loader

package uihost

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
	"sinan/internal/platform"
	"sinan/internal/plugin/uiview"
	"sinan/internal/theme"
	protocol "sinan/packages/plugin-protocol"
	themesdk "sinan/packages/plugin-sdk/theme"
)

//go:embed webview_page_bridge.js
var webviewPageBridge string

const EmbeddedSupported = true
const EmbeddedLoadTimeout = 20 * time.Second

// webviewController2IID is ICoreWebView2Controller2, which exposes
// put_DefaultBackgroundColor (vtable slot 27). Missing on runtimes older than
// 1.0.774.44; callers treat it as cosmetic and keep the engine default.
const webviewController2IID = "c979903e-d4ca-4228-92eb-47ee3fa96eab"

var webviewUser32 = windows.NewLazySystemDLL("user32.dll")
var webviewGetClientRect = webviewUser32.NewProc("GetClientRect")
var webviewGetDPI = webviewUser32.NewProc("GetDpiForWindow")
var webviewGetKeyState = webviewUser32.NewProc("GetKeyState")
var webviewCreateWindow = webviewUser32.NewProc("CreateWindowExW")
var webviewDestroyWindow = webviewUser32.NewProc("DestroyWindow")
var webviewSetWindowPos = webviewUser32.NewProc("SetWindowPos")
var webviewMemStream = windows.NewLazySystemDLL("ole32.dll").NewProc("CreateStreamOnHGlobal")

const (
	webviewChildWindow   = 0x40000000 // WS_CHILD
	webviewClipChildren  = 0x02000000 // WS_CLIPCHILDREN
	webviewHWNDTop       = 0
	webviewSWPNoActivate = 0x0010
	webviewSWPShowWindow = 0x0040
)

type webviewSubscription struct {
	owner  *webviewCOM
	remove int
	token  int64
}

type Embedded struct {
	session   *uiview.Session
	transport *webviewTransport
	invoke    func(func())
	action    func(int)
	done      chan struct{}
	ready     chan error
	closed    atomic.Bool
	// Everything below is accessed only on the Wails UI thread.
	hwnd                                           uintptr
	env                                            *webviewCOM
	controller, web                                *webviewCOM
	subscriptions                                  []webviewSubscription
	callbacks                                      []*webviewCallback
	profileName                                    string
	creating                                       bool
	pluginHost                                     uintptr
	startupErr                                     error
	script                                         string
	status                                         int
	shown, detached, callPending, heartbeatPending bool
	themeRevision, shortcutRevision                uint64
	shortcut                                       string
	heartbeat                                      time.Time
	background                                     uint32
	lastWidth, lastHeight                          int32
	lastDPI                                        uint32
	lastShown, boundsSet                           bool
}

// One environment and browser process serve every embedded view. Each view gets
// its own named InPrivate profile, so cookies, storage and caches stay per-view;
// the trade-off is that a browser-process failure affects all open plugin views.
// See ADR 0094.
type webviewSharedEnvironment struct {
	com        *webviewCOM
	creating   bool
	generation uint64
	queued     []*Embedded
}

var sharedWebviewEnvironment webviewSharedEnvironment

func failQueuedWebviews(message string) {
	shared := &sharedWebviewEnvironment
	queued := shared.queued
	shared.queued = nil
	for _, e := range queued {
		e.startupErr = errors.New(message)
		e.finishCreation()
		e.fail()
	}
}

type webviewSharedEnvironmentHandler struct{ generation uint64 }

func (h *webviewSharedEnvironmentHandler) EnvironmentCompleted(code webviewloader.HRESULT, env *webviewloader.ICoreWebView2Environment) webviewloader.HRESULT {
	shared := &sharedWebviewEnvironment
	if h.generation != shared.generation {
		// Late completion from an attempt that already timed out. Drop the
		// owned reference so the abandoned browser process can exit.
		if code >= 0 && env != nil {
			if owned, err := (*webviewCOM)(unsafe.Pointer(env)).query("ee0eb9df-6f12-46ce-b53f-3f47b9c928e0"); err == nil {
				owned.release()
			}
		}
		return 0
	}
	shared.creating = false
	var owned *webviewCOM
	if code >= 0 && env != nil {
		// The loader releases its borrowed environment after this callback. QI
		// gives us an owned reference and fails closed on unsupported runtimes.
		owned, _ = (*webviewCOM)(unsafe.Pointer(env)).query("ee0eb9df-6f12-46ce-b53f-3f47b9c928e0")
	}
	if owned == nil {
		failQueuedWebviews("无法准备隔离 WebView2，请检查运行时版本")
		return 0
	}
	shared.com = owned
	queued := shared.queued
	shared.queued = nil
	for _, e := range queued {
		e.createController(owned)
	}
	return 0
}

// acquireWebviewController creates the shared environment on first use and
// queues views until it is ready. Runs on the UI thread.
func (e *Embedded) acquireWebviewController() {
	shared := &sharedWebviewEnvironment
	if shared.com != nil {
		e.createController(shared.com)
		return
	}
	shared.queued = append(shared.queued, e)
	if shared.creating {
		return
	}
	shared.creating = true
	shared.generation++
	generation := shared.generation
	dir, err := webviewEnvironmentDir()
	if err != nil {
		shared.creating = false
		failQueuedWebviews("无法创建隔离 WebView2 用户数据目录")
		return
	}
	if err = webviewloader.CreateCoreWebView2EnvironmentWithOptions(&webviewSharedEnvironmentHandler{generation: generation},
		webviewloader.WithUserDataFolder(dir),
		webviewloader.WithExclusiveUserDataFolderAccess(true),
		webviewloader.WithAllowSingleSignOnUsingOSPrimaryAccount(false),
		webviewloader.WithTargetCompatibleBrowserVersion("119.0.0.0")); err != nil {
		shared.creating = false
		failQueuedWebviews("无法准备隔离 WebView2，请检查运行时版本")
		return
	}
	// A lost callback must not block every later view; reset and allow a retry.
	invoke := e.invoke
	time.AfterFunc(EmbeddedLoadTimeout, func() {
		invoke(func() {
			if shared.generation != generation || !shared.creating {
				return
			}
			shared.creating = false
			shared.generation++
			failQueuedWebviews("无法准备隔离 WebView2，请检查运行时版本")
		})
	})
}

// createController binds one hidden child HWND to its own InPrivate profile.
func (e *Embedded) createController(env *webviewCOM) {
	if e.finishCreation() {
		return
	}
	options, err := env.object(20)
	if err != nil {
		e.fail()
		return
	}
	defer options.release()
	if e.profileName == "" {
		e.profileName = webviewProfileName()
	}
	if options.call(4, uintptr(unsafe.Pointer(webviewString(e.profileName)))) != nil || options.call(6, 1) != nil {
		e.fail()
		return
	}
	private, err := options.number(5)
	if err != nil || private != 1 {
		e.fail()
		return
	}
	callback := e.callback("6c4819f3-c9b7-4260-8127-c9f5bde7f68c", func(code uintptr, result unsafe.Pointer) uintptr {
		controller := (*webviewCOM)(result)
		if e.closed.Load() {
			if controller != nil {
				_ = controller.call(24)
			}
			e.finishCreation()
			return 0
		}
		e.finishCreation()
		if int32(code) < 0 || controller == nil {
			e.fail()
			return 0
		}
		_ = controller.call(1)
		e.controller = controller
		switch {
		case e.initializeController() != nil:
			e.fail()
		case e.session == nil:
			// Warm, unclaimed controller: load an empty document so the renderer
			// and GPU processes start before a real plugin page is handed over.
			e.preload()
		default:
			e.loadBoundPage()
		}
		return 0
	})
	e.creating = true
	e.env = env
	if env.call(21, e.pluginHost, uintptr(unsafe.Pointer(options)), callback.pointer()) != nil {
		e.finishCreation()
		e.fail()
	}
}

// webviewEnvironmentDir returns the shared user data folder, preferring the
// host-provided location, then the user cache, then the system temp directory.
func webviewEnvironmentDir() (string, error) {
	var roots []string
	if root := webviewProfileRootDir(); root != "" {
		roots = append(roots, root)
	} else if base, err := os.UserCacheDir(); err == nil && base != "" {
		// Only when the host provided no per-instance root; a shared cache path
		// would let daily and dev instances contend for the same profile.
		roots = append(roots, filepath.Join(base, "Sinan", "webview2"))
	}
	for _, root := range roots {
		if os.MkdirAll(root, 0o700) != nil {
			continue
		}
		probe, err := os.MkdirTemp(root, "probe-")
		if err != nil {
			continue
		}
		_ = os.RemoveAll(probe)
		return root, nil
	}
	return os.MkdirTemp("", "sinan-webview2-")
}

var webviewProfileSequence atomic.Uint64

// webviewProfileName returns a unique InPrivate profile name for one controller,
// so views sharing the browser process never share cookies or storage.
func webviewProfileName() string {
	var token [8]byte
	if _, err := rand.Read(token[:]); err == nil {
		return "v" + hex.EncodeToString(token[:])
	}
	return "v" + strconv.FormatUint(webviewProfileSequence.Add(1), 16)
}

// startWebview runs on the UI thread. The hidden child is the controller's
// explicit parent, so z-order never depends on which HWND Chromium creates.
func startWebview(hwnd uintptr, invoke func(func())) *Embedded {
	e := &Embedded{hwnd: hwnd, invoke: invoke, done: make(chan struct{}), ready: make(chan error, 1), creating: true}
	e.pluginHost, _, _ = webviewCreateWindow.Call(0, uintptr(unsafe.Pointer(webviewString("STATIC"))), 0,
		webviewChildWindow|webviewClipChildren, 0, 0, 0, 0, hwnd, 0, 0, 0)
	if e.pluginHost == 0 {
		e.fail()
		return e
	}
	e.acquireWebviewController()
	return e
}

func (e *Embedded) finishCreation() bool {
	e.creating = false
	return e.closed.Load()
}

func (e *Embedded) loadBoundPage() {
	if e.session == nil || e.controller == nil {
		return
	}
	if !e.session.Active() || e.setup() != nil {
		e.fail()
	}
}

// preload spins up the renderer for an unused warm controller. No plugin policy
// is installed here; setup() still runs on takeover before the real navigation.
func (e *Embedded) preload() {
	if e.web == nil || e.closed.Load() {
		return
	}
	if err := e.web.call(6, uintptr(unsafe.Pointer(webviewString("<!doctype html><meta charset=\"utf-8\"><body></body>")))); err != nil {
		e.fail()
	}
}

// themeBackgroundColour packs the active theme background as a COREWEBVIEW2_COLOR
// ({A,R,G,B} passed as a 32-bit struct) so WebView2 does not flash white before
// the first painted frame. Unknown tokens fall back to opaque white.
func themeBackgroundColour(state protocol.ThemeState) uint32 {
	definition := state.Light
	dark := state.Mode == "dark"
	if state.Mode == "system" {
		dark = platform.SystemDark()
	}
	if dark {
		definition = state.Dark
	}
	value := definition.Tokens["background"]
	if len(value) != 7 || value[0] != '#' {
		return 0xffffffff
	}
	number, err := strconv.ParseUint(value[1:], 16, 32)
	if err != nil {
		return 0xffffffff
	}
	red, green, blue := uint8(number>>16), uint8(number>>8), uint8(number)
	return uint32(0xff) | uint32(red)<<8 | uint32(green)<<16 | uint32(blue)<<24
}

func (e *Embedded) applyBackground() {
	if e.controller == nil {
		return
	}
	controller2, err := e.controller.query(webviewController2IID)
	if err != nil || controller2 == nil {
		return
	}
	defer controller2.release()
	_ = controller2.call(27, uintptr(e.background))
}

func PrepareEmbedded(ctx context.Context, session *uiview.Session, window func() unsafe.Pointer, state protocol.ThemeState, shortcut string, action func(int), invoke func(func())) (*Embedded, error) {
	if session == nil || window == nil || invoke == nil || theme.ValidateState(state) != nil {
		return nil, errors.New("插件视图不可用")
	}
	bridge, err := newNativeBridge(session, session.EntryURL())
	if err != nil {
		return nil, err
	}
	var e *Embedded
	invoke(func() {
		hwnd := uintptr(window())
		if hwnd == 0 || warmWebviews.stopped || ctx.Err() != nil || !session.Active() {
			return
		}
		e = warmWebviews.take(hwnd)
		if e == nil {
			e = startWebview(hwnd, invoke)
		}
		if e.status < 0 {
			return
		}
		e.session = session
		e.transport = newWebviewTransport(bridge)
		e.action = action
		e.themeRevision = state.Revision
		e.background = themeBackgroundColour(state)
		e.shortcut = shortcut
		entryJSON, _ := json.Marshal(e.transport.entry)
		stateJSON, _ := json.Marshal(state)
		e.script = strings.ReplaceAll(webviewPageBridge, "__SINAN_ENTRY__", string(entryJSON)) + ";" + themesdk.Runtime + ";window.__sinanApplyTheme(" + string(stateJSON) + ");"
		e.loadBoundPage()
	})
	if e == nil {
		return nil, errors.New("插件页面已取消或窗口不可用")
	}
	unsubscribe := session.OnRevoke(func() { go e.Close() })
	go func() { <-e.done; unsubscribe() }()
	select {
	case err := <-e.ready:
		if err == nil && ctx.Err() == nil && session.Active() && !e.closed.Load() {
			go e.monitor()
			// Refill after the requested page is ready, so cold starts do not compete.
			go invoke(func() {
				if warmWebviews.hwnd == e.hwnd {
					warmWebviews.fill(invoke)
				}
			})
			return e, nil
		}
		e.Close()
		if err != nil {
			return nil, err
		}
		return nil, errors.New("插件页面已关闭或已取消")
	case <-ctx.Done():
		e.Close()
		return nil, errors.New("插件页面加载超时或已取消")
	case <-e.done:
		return nil, errors.New("插件页面已关闭")
	}
}

func (e *Embedded) callback(id string, run func(uintptr, unsafe.Pointer) uintptr) *webviewCallback {
	c := newWebviewCallback(id, run)
	e.callbacks = append(e.callbacks, c)
	return c
}
func (e *Embedded) event(owner *webviewCOM, add, remove int, id string, run func(*webviewCOM) error) error {
	callback := e.callback(id, func(_ uintptr, arg unsafe.Pointer) uintptr {
		defer func() {
			if recover() != nil {
				e.fail()
			}
		}()
		if e.closed.Load() {
			return 0
		}
		if err := run((*webviewCOM)(arg)); err != nil {
			e.fail()
		}
		return 0
	})
	var token int64
	if err := owner.call(add, callback.pointer(), uintptr(unsafe.Pointer(&token))); err != nil {
		return err
	}
	// Hold an owner reference until its handler has been removed.
	_ = owner.call(1)
	e.subscriptions = append(e.subscriptions, webviewSubscription{owner, remove, token})
	return nil
}
func (e *Embedded) initializeController() error {
	if err := e.controller.call(4, 0); err != nil {
		return err
	}
	var err error
	e.web, err = e.controller.object(25)
	if err != nil {
		return err
	}
	// Watch idle controllers as well, so a failed renderer cannot be handed out.
	return e.event(e.web, 25, 26, "79e0aea4-990b-42d9-aa1d-0fcc2e5bc7f1", func(*webviewCOM) error {
		return errors.New("渲染进程已终止")
	})
}

func (e *Embedded) setup() error {
	settings, err := e.web.object(3)
	if err != nil {
		return err
	}
	defer settings.release()
	for _, slot := range []int{8, 10, 12, 14, 16, 18, 20} {
		if err = settings.call(slot, 0); err != nil {
			return err
		}
	}
	settings3, err := settings.query("fdb5ab74-af33-4854-84f0-0a631deb5eba")
	if err != nil {
		return err
	}
	defer settings3.release()
	if err = settings3.call(24, 0); err != nil {
		return err
	}
	// Set the pre-paint background before navigation so the first frame does not
	// expose the engine's default white.
	e.applyBackground()
	if err = e.event(e.web, 7, 8, "9adbe429-f36d-432b-9ddc-f8881fbd76e3", func(args *webviewCOM) error {
		uri, err := args.text(3, 1024)
		redirect, redirectErr := args.number(5)
		if err != nil || redirectErr != nil || redirect != 0 || !e.transport.navigate(uri, true) {
			return args.call(8, 1)
		}
		return nil
	}); err != nil {
		return err
	}
	if err = e.event(e.web, 17, 18, "9adbe429-f36d-432b-9ddc-f8881fbd76e3", func(args *webviewCOM) error { return args.call(8, 1) }); err != nil {
		return err
	}
	if err = e.event(e.web, 15, 16, "d33a35bf-1c49-4f98-93ab-006e0533fe1c", func(args *webviewCOM) error {
		success, err := args.number(3)
		if err != nil || success == 0 {
			return errors.New("导航失败")
		}
		return nil
	}); err != nil {
		return err
	}
	if err = e.event(e.web, 23, 24, "15e1c6a3-c72a-4df3-91d7-d097fbec6bfd", func(args *webviewCOM) error { return args.call(7, 2) }); err != nil {
		return err
	}
	if err = e.event(e.web, 44, 45, "d4c185fe-c81c-4989-97af-2d3fa7ab5651", func(args *webviewCOM) error { return args.call(6, 1) }); err != nil {
		return err
	}
	// No Accept call: with default dialogs disabled, this leaves dialogs canceled.
	if err = e.event(e.web, 21, 22, "ef381bf9-afa8-4e37-91c4-8ac48524bdfb", func(*webviewCOM) error { return nil }); err != nil {
		return err
	}
	if err = e.event(e.web, 59, 60, "5c19e9e0-092f-486b-affa-ca8231913039", func(*webviewCOM) error { go e.Close(); return nil }); err != nil {
		return err
	}
	if err = e.event(e.web, 55, 56, "ab00b74c-15f1-4646-80e8-e76341d25d71", e.resource); err != nil {
		return err
	}
	if err = e.web.call(57, uintptr(unsafe.Pointer(webviewString("*"))), 0); err != nil {
		return err
	}
	if err = e.event(e.web, 34, 35, "57213f19-00e6-49fa-8e07-898ea01ecbd2", e.message); err != nil {
		return err
	}
	web4, err := e.web.query("20d02d59-6df2-42dc-bd06-f98a694b1302")
	if err != nil {
		return err
	}
	defer web4.release()
	if err = e.event(web4, 75, 76, "efedc989-c396-41ca-83f7-07f845a55724", func(args *webviewCOM) error {
		if err := args.call(5, 1); err != nil {
			return err
		}
		return args.call(9, 1)
	}); err != nil {
		return err
	}
	if err = e.event(e.controller, 19, 20, "b29c7e28-fa79-41a8-8e44-65811c76dcb2", e.key); err != nil {
		return err
	}
	if err = e.resize(); err != nil {
		return err
	}
	// Both asynchronous policy operations must complete before the first load.
	// CDP stays host-private; it is never exposed through the page's narrow bridge.
	cdp := e.callback("5c4889f0-5ef6-4c5a-952c-d8f1b92d0574", func(code uintptr, _ unsafe.Pointer) uintptr {
		if e.closed.Load() {
			return 0
		}
		if int32(code) < 0 {
			e.fail()
			return 0
		}
		completion := e.callback("b99369f3-9b11-47b5-bc6f-8e7895fcea17", func(code uintptr, _ unsafe.Pointer) uintptr {
			if !e.closed.Load() {
				if int32(code) < 0 || e.web.call(5, uintptr(unsafe.Pointer(webviewString(e.transport.entry)))) != nil {
					e.fail()
				}
			}
			return 0
		})
		if e.web.call(27, uintptr(unsafe.Pointer(webviewString(e.script))), completion.pointer()) != nil {
			e.fail()
		}
		return 0
	})
	return e.web.call(36, uintptr(unsafe.Pointer(webviewString("Page.setInterceptFileChooserDialog"))), uintptr(unsafe.Pointer(webviewString(`{"enabled":true}`))), cdp.pointer())
}

func (e *Embedded) resource(args *webviewCOM) error {
	// Install a deny response before reading page-controlled request metadata.
	// Later stream/allocation/parser failures retain it, even before teardown.
	if err := e.resourceResponse(args, 404, "Not Found", "text/plain", nil); err != nil {
		return err
	}
	request, err := args.object(3)
	if err != nil {
		return err
	}
	defer request.release()
	uri, uriErr := request.text(3, 1024)
	method, methodErr := request.text(5, 16)
	if uriErr != nil || methodErr != nil {
		e.transport.bridge.consume(0)
		return nil
	}
	resource, ok := e.transport.resource(method, uri)
	if !ok {
		return nil
	}
	return e.resourceResponse(args, 200, "OK", resource.MIME, resource.Data)
}
func (e *Embedded) resourceResponse(args *webviewCOM, status uintptr, reason, mime string, data []byte) error {
	// An owned HGLOBAL stream copies the snapshot; no Go buffer is retained.
	var stream *webviewCOM
	if len(data) > 0 {
		result, _, _ := webviewMemStream.Call(0, 1, uintptr(unsafe.Pointer(&stream)))
		if int32(result) < 0 || stream == nil {
			return errors.New("无法创建插件资源流")
		}
		defer stream.release()
		var written uint32
		if err := stream.call(4, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), uintptr(unsafe.Pointer(&written))); err != nil || int(written) != len(data) {
			return errors.New("无法写入插件资源流")
		}
		var position uint64
		if err := stream.call(5, 0, 0, uintptr(unsafe.Pointer(&position))); err != nil {
			return err
		}
	}

	if strings.ContainsAny(mime, "\r\n") {
		return errors.New("插件资源类型无效")
	}
	headers := "Content-Type: " + mime + "\r\nContent-Security-Policy: " + e.transport.csp() + "\r\nCache-Control: no-store\r\nX-Content-Type-Options: nosniff\r\n"
	var response *webviewCOM
	if err := e.env.call(4, uintptr(unsafe.Pointer(stream)), status, uintptr(unsafe.Pointer(webviewString(reason))), uintptr(unsafe.Pointer(webviewString(headers))), uintptr(unsafe.Pointer(&response))); err != nil {
		return err
	}
	if response == nil {
		return errors.New("无法创建插件资源响应")
	}
	defer response.release()
	return args.call(5, uintptr(unsafe.Pointer(response)))
}
func (e *Embedded) message(args *webviewCOM) error {
	source, err := args.text(3, 1024)
	if err != nil {
		return err
	}
	data, err := args.text(4, webviewMaxEnvelope)
	if err != nil {
		e.transport.bridge.consume(0)
		return nil
	}
	envelope, ok := e.transport.receive(source, []byte(data))
	if !ok {
		return nil
	}
	// This is the top-level CoreWebView2 event, not a frame's event. No provenance
	// is inferred from JavaScript-supplied origin/frame fields.
	if envelope.Kind == "message" {
		action, err := e.transport.bridge.Message(e.session.EntryURL(), true, envelope.Request)
		if err != nil {
			return nil
		}
		if action == uiview.Ready && e.status == 0 {
			e.status = 1
			e.heartbeat = time.Now()
			e.ready <- nil
		}
		if action == uiview.Close {
			go e.Close()
		}
		return nil
	}
	if e.callPending {
		e.transport.bridge.consume(0)
		e.reply(envelope.ID, nil, true)
		return nil
	}
	e.callPending = true
	go func() {
		value, err := e.transport.bridge.Call(e.session.EntryURL(), true, envelope.Request)
		if err == nil {
			value, err = e.transport.callResult(envelope.Request, value)
		}
		e.invoke(func() {
			e.callPending = false
			if !e.closed.Load() && e.session.Active() {
				e.reply(envelope.ID, value, err != nil)
			}
		})
	}()
	return nil
}
func (e *Embedded) reply(id uint64, value json.RawMessage, failed bool) {
	if e.closed.Load() || !e.session.Active() {
		return
	}
	reply := struct {
		Channel string          `json:"channel"`
		ID      uint64          `json:"id"`
		Result  json.RawMessage `json:"result,omitempty"`
		Error   string          `json:"error,omitempty"`
	}{Channel: "sinan:reply", ID: id, Result: value}
	if failed {
		reply.Result = nil
		reply.Error = "UI 调用失败或会话已关闭"
	}
	data, err := json.Marshal(reply)
	if err != nil || e.web.call(32, uintptr(unsafe.Pointer(webviewString(string(data))))) != nil {
		e.fail()
	}
}
func (e *Embedded) key(args *webviewCOM) error {
	if !e.shown || !e.session.Active() {
		return nil
	}
	kind, err := args.number(3)
	if err != nil {
		return err
	}
	if kind != 0 && kind != 2 {
		return nil
	}
	vk, err := args.number(4)
	if err != nil {
		return err
	}
	flags, err := args.number(5)
	if err != nil {
		return err
	}
	var mods uint32
	for _, key := range []struct {
		vk  uintptr
		mod uint32
	}{{0x11, webviewCtrl}, {0x10, webviewShift}, {0x12, webviewAlt}, {0x5b, webviewMeta}, {0x5c, webviewMeta}} {
		state, _, _ := webviewGetKeyState.Call(key.vk)
		if state&0x8000 != 0 {
			mods |= key.mod
		}
	}
	rightAlt, _, _ := webviewGetKeyState.Call(0xa5)
	if rightAlt&0x8000 != 0 && mods&(webviewCtrl|webviewAlt) == webviewCtrl|webviewAlt {
		mods |= webviewAltGraph
	}
	action := webviewShortcutAction(e.shortcut, vk, (flags>>16)&0xff, mods, flags&(1<<30) != 0)
	if action == 0 {
		return nil
	}
	if err := args.call(8, 1); err != nil {
		return err
	}
	if e.action != nil {
		go func() {
			if e.session.Active() {
				e.action(action)
			}
		}()
	}
	return nil
}
func (e *Embedded) resize() error { return e.applyBounds(true) }

// resizeIfChanged keeps the periodic monitor from re-running native layout and
// bounds writes when nothing moved, but still notifies WebView2 of a moved
// parent window every tick.
func (e *Embedded) resizeIfChanged() error { return e.applyBounds(false) }

func (e *Embedded) applyBounds(force bool) error {
	var rect webviewRect
	result, _, _ := webviewGetClientRect.Call(e.hwnd, uintptr(unsafe.Pointer(&rect)))
	if result == 0 {
		return errors.New("插件父窗口不可用")
	}
	dpi := uint32(96)
	if webviewGetDPI.Find() == nil {
		value, _, _ := webviewGetDPI.Call(e.hwnd)
		dpi = uint32(value)
	}
	bounds := webviewBodyBounds(rect.Right, rect.Bottom, dpi, e.detached)
	width, height := bounds.Right-bounds.Left, bounds.Bottom-bounds.Top
	if force || !e.boundsSet || width != e.lastWidth || height != e.lastHeight || dpi != e.lastDPI || e.shown != e.lastShown {
		flags := uintptr(webviewSWPNoActivate)
		if e.shown {
			flags |= webviewSWPShowWindow
		}
		result, _, _ = webviewSetWindowPos.Call(e.pluginHost, webviewHWNDTop, uintptr(bounds.Left),
			uintptr(bounds.Top), uintptr(width), uintptr(height), flags)
		if result == 0 {
			return errors.New("无法调整插件子窗口")
		}
		if err := setWebviewBounds(e.controller, &webviewRect{Right: width, Bottom: height}); err != nil {
			return err
		}
		e.lastWidth, e.lastHeight, e.lastDPI, e.lastShown, e.boundsSet = width, height, dpi, e.shown, true
	}
	// Parent (or any ancestor) may have moved without changing our size.
	return e.controller.call(23)
}
func (e *Embedded) fail() {
	if e.status < 0 {
		return
	}
	if e.status == 0 {
		err := e.startupErr
		if err == nil {
			err = errors.New("无法准备隔离 WebView2，请检查运行时版本")
		}
		e.ready <- err
	}
	e.status = -1
	// Close synchronously before returning a resource failure, so an unset
	// Response can never fall through to network handling.
	if e.web != nil {
		_ = e.web.call(43)
	}
	if e.controller != nil {
		_ = e.controller.call(24)
	}
	if e.session != nil {
		e.session.Revoke()
	}
	go e.Close()
}
func (e *Embedded) monitor() {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(time.Hour)
	defer deadline.Stop()
	for {
		select {
		case <-e.done:
			return
		case <-deadline.C:
			e.Close()
			return
		case <-ticker.C:
			e.invoke(func() {
				if e.closed.Load() {
					return
				}
				if e.resizeIfChanged() != nil || time.Since(e.heartbeat) > time.Second {
					e.fail()
					return
				}
				if e.heartbeatPending {
					return
				}
				e.heartbeatPending = true
				callback := newWebviewCallback("49511172-cc67-4bca-9923-137112f4c4cc", func(code uintptr, result unsafe.Pointer) uintptr {
					e.heartbeatPending = false
					if e.closed.Load() {
						return 0
					}
					text, err := webviewUTF16Text((*uint16)(result), 16)
					if int32(code) < 0 || err != nil || text != "true" {
						e.fail()
					} else {
						e.heartbeat = time.Now()
					}
					return 0
				})
				// The async API owns its own reference until completion; do not accumulate
				// a callback in e.callbacks on every heartbeat.
				err := e.web.call(29, uintptr(unsafe.Pointer(webviewString("true"))), callback.pointer())
				callback.release()
				if err != nil {
					e.fail()
				}
			})
		}
	}
}
func (e *Embedded) Done() <-chan struct{} { return e.done }
func (e *Embedded) Show() {
	e.invoke(func() {
		if !e.closed.Load() && e.status == 1 {
			if e.controller.call(4, 1) != nil {
				e.fail()
				return
			}
			e.shown = true
			if e.resize() != nil || e.controller.call(12, 0) != nil {
				e.fail()
			}
		}
	})
}
func (e *Embedded) Close() {
	if !e.closed.Load() {
		e.invoke(e.closeOnUIThread)
	}
}

func (e *Embedded) closeOnUIThread() {
	if !e.closed.CompareAndSwap(false, true) {
		return
	}
	if e.session != nil {
		e.session.Revoke()
	}
	for _, s := range e.subscriptions {
		_ = s.owner.call(s.remove, uintptr(s.token))
		s.owner.release()
	}
	e.subscriptions = nil
	if e.controller != nil {
		_ = e.controller.call(24)
	}
	e.web.release()
	e.controller.release()
	e.web = nil
	e.controller = nil
	// The environment is shared by every view and released with the process.
	e.env = nil
	for _, callback := range e.callbacks {
		callback.release()
	}
	e.callbacks = nil
	if e.pluginHost != 0 {
		webviewDestroyWindow.Call(e.pluginHost)
		e.pluginHost = 0
	}
	close(e.done)
}

func (e *Embedded) SetTheme(state protocol.ThemeState) {
	if theme.ValidateState(state) != nil {
		return
	}
	data, _ := json.Marshal(state)
	e.invoke(func() {
		if !e.closed.Load() && state.Revision >= e.themeRevision {
			e.themeRevision = state.Revision
			e.background = themeBackgroundColour(state)
			e.applyBackground()
			if e.web.call(29, uintptr(unsafe.Pointer(webviewString("window.__sinanApplyTheme("+string(data)+");"))), 0) != nil {
				e.fail()
			}
		}
	})
}
func (e *Embedded) SetDetachShortcut(shortcut string, revision uint64) {
	e.invoke(func() {
		if !e.closed.Load() && revision >= e.shortcutRevision {
			e.shortcutRevision = revision
			e.shortcut = shortcut
		}
	})
}
func (e *Embedded) SetDetached() {
	e.invoke(func() {
		if !e.closed.Load() {
			e.detached = true
			if e.resize() != nil {
				e.fail()
			}
		}
	})
}
