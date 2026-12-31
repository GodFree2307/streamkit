//go:build windows

package tray

import (
	"context"
	"errors"
	"os"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	autostartKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	autostartName    = "OpenStreamDashboard"

	wmDestroy    = 0x0002
	wmCommand    = 0x0111
	wmUser       = 0x0400
	wmTrayIcon   = wmUser + 1
	wmLButtonUp  = 0x0202
	wmLButtonDbl = 0x0203
	wmRButtonUp  = 0x0205
	wmNull       = 0x0000
	wmQuitApp    = wmUser + 2

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nimAdd     = 0x00000000
	nimDelete  = 0x00000002

	mfString       = 0x00000000
	mfChecked      = 0x00000008
	mfUnchecked    = 0x00000000
	mfSeparator    = 0x00000800
	tpmBottomAln   = 0x0020
	tpmRightBtn    = 0x0002
	tpmReturnCmd   = 0x0100
	idiApplication = 32512
	swShowNormal   = 1

	menuOpenID      = 1001
	menuAutostartID = 1002
	menuQuitID      = 1003
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
	procRegisterClassExW = user32.NewProc("RegisterClassExW")
	procCreateWindowExW  = user32.NewProc("CreateWindowExW")
	procDestroyWindow    = user32.NewProc("DestroyWindow")
	procDefWindowProcW   = user32.NewProc("DefWindowProcW")
	procGetMessageW      = user32.NewProc("GetMessageW")
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procDispatchMessageW = user32.NewProc("DispatchMessageW")
	procPostQuitMessage  = user32.NewProc("PostQuitMessage")
	procPostMessageW     = user32.NewProc("PostMessageW")
	procLoadIconW        = user32.NewProc("LoadIconW")
	procCreatePopupMenu  = user32.NewProc("CreatePopupMenu")
	procAppendMenuW      = user32.NewProc("AppendMenuW")
	procDestroyMenu      = user32.NewProc("DestroyMenu")
	procTrackPopupMenu   = user32.NewProc("TrackPopupMenu")
	procGetCursorPos     = user32.NewProc("GetCursorPos")
	procSetForegroundWnd = user32.NewProc("SetForegroundWindow")
	procShellNotifyIconW = shell32.NewProc("Shell_NotifyIconW")
	procShellExecuteW    = shell32.NewProc("ShellExecuteW")
)

type point struct {
	x int32
	y int32
}

type msgStruct struct {
	hWnd     windows.Handle
	message  uint32
	wParam   uintptr
	lParam   uintptr
	time     uint32
	pt       point
	lPrivate uint32
}

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     windows.Handle
	hIcon         windows.Handle
	hCursor       windows.Handle
	hbrBackground windows.Handle
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       windows.Handle
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             windows.Handle
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            windows.Handle
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         windows.GUID
	hBalloonIcon     windows.Handle
}

type trayRuntime struct {
	cfg Config
}

var (
	activeMu  sync.Mutex
	activeRun *trayRuntime
)

// Supported reports whether native system tray integration is available on this OS.
func Supported() bool { return true }

func openBrowser(rawURL string) error {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(rawURL)
	if err != nil {
		return err
	}
	r, _, callErr := procShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(target)), 0, 0, swShowNormal)
	if r <= 32 {
		if callErr != nil && callErr != windows.ERROR_SUCCESS {
			return callErr
		}
		return errors.New("ShellExecuteW failed to open browser")
	}
	return nil
}

// AutostartEnabled reports whether the executable is configured to run at Windows login.
func AutostartEnabled() (bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, autostartKeyPath, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer k.Close()
	val, _, err := k.GetStringValue(autostartName)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return val != "", nil
}

// SetAutostart adds or removes the HKCU Run-key entry for the current executable.
func SetAutostart(enable bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, autostartKeyPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !enable {
		err = k.DeleteValue(autostartName)
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return k.SetStringValue(autostartName, `"`+exe+`"`)
}

func showContextMenu(hWnd windows.Handle, rt *trayRuntime) {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	openText, _ := windows.UTF16PtrFromString("Открыть панель")
	autoText, _ := windows.UTF16PtrFromString("Автозапуск с Windows")
	quitText, _ := windows.UTF16PtrFromString("Выход")

	enabled, _ := AutostartEnabled()
	autoFlags := uintptr(mfString | mfUnchecked)
	if enabled {
		autoFlags = uintptr(mfString | mfChecked)
	}

	procAppendMenuW.Call(menu, mfString, menuOpenID, uintptr(unsafe.Pointer(openText)))
	procAppendMenuW.Call(menu, autoFlags, menuAutostartID, uintptr(unsafe.Pointer(autoText)))
	procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	procAppendMenuW.Call(menu, mfString, menuQuitID, uintptr(unsafe.Pointer(quitText)))

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWnd.Call(uintptr(hWnd))
	cmd, _, _ := procTrackPopupMenu.Call(
		menu,
		tpmRightBtn|tpmBottomAln|tpmReturnCmd,
		uintptr(pt.x),
		uintptr(pt.y),
		0,
		uintptr(hWnd),
		0,
	)
	procPostMessageW.Call(uintptr(hWnd), wmNull, 0, 0)
	handleMenuCommand(uint32(cmd), hWnd, rt)
}

func handleMenuCommand(id uint32, hWnd windows.Handle, rt *trayRuntime) {
	if rt == nil {
		return
	}
	switch id {
	case menuOpenID:
		_ = OpenURL(rt.cfg.URL)
	case menuAutostartID:
		cur, _ := AutostartEnabled()
		_ = SetAutostart(!cur)
	case menuQuitID:
		if rt.cfg.OnQuit != nil {
			rt.cfg.OnQuit()
		}
		procDestroyWindow.Call(uintptr(hWnd))
	}
}

func wndProc(hWnd windows.Handle, msg uint32, wParam, lParam uintptr) uintptr {
	activeMu.Lock()
	rt := activeRun
	activeMu.Unlock()

	switch msg {
	case wmTrayIcon:
		switch lParam {
		case wmLButtonUp, wmLButtonDbl:
			if rt != nil {
				_ = OpenURL(rt.cfg.URL)
			}
		case wmRButtonUp:
			showContextMenu(hWnd, rt)
		}
		return 0
	case wmCommand:
		handleMenuCommand(uint32(wParam&0xffff), hWnd, rt)
		return 0
	case wmQuitApp:
		procDestroyWindow.Call(uintptr(hWnd))
		return 0
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(uintptr(hWnd), uintptr(msg), wParam, lParam)
	return ret
}

// Run creates the Windows system tray icon and runs its message loop until quit or ctx cancellation.
func Run(ctx context.Context, cfg Config) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	className, err := windows.UTF16PtrFromString("OpenStreamDashboardTray")
	if err != nil {
		return err
	}
	hInst, _, _ := procGetModuleHandleW.Call(0)
	icon, _, _ := procLoadIconW.Call(0, idiApplication)

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   syscall.NewCallback(wndProc),
		hInstance:     windows.Handle(hInst),
		hIcon:         windows.Handle(icon),
		lpszClassName: className,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	rt := &trayRuntime{cfg: cfg}
	activeMu.Lock()
	activeRun = rt
	activeMu.Unlock()
	defer func() {
		activeMu.Lock()
		if activeRun == rt {
			activeRun = nil
		}
		activeMu.Unlock()
	}()

	windowTitle, _ := windows.UTF16PtrFromString("Open Stream Dashboard")
	hWnd, _, callErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(windowTitle)),
		0,
		0, 0, 0, 0,
		0, 0, hInst, 0,
	)
	if hWnd == 0 {
		return callErr
	}

	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(notifyIconDataW{}))
	nid.hWnd = windows.Handle(hWnd)
	nid.uID = 1
	nid.uFlags = nifMessage | nifIcon | nifTip
	nid.uCallbackMessage = wmTrayIcon
	nid.hIcon = windows.Handle(icon)
	tip := cfg.Tooltip
	if tip == "" {
		tip = "Open Stream Dashboard"
	}
	tipUTF16, _ := windows.UTF16FromString(tip)
	copy(nid.szTip[:len(nid.szTip)-1], tipUTF16)

	procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	defer procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))

	if cfg.OpenBrowser && cfg.URL != "" {
		go func() { _ = OpenURL(cfg.URL) }()
	}

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			procPostMessageW.Call(hWnd, wmQuitApp, 0, 0)
		case <-done:
		}
	}()

	var m msgStruct
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	return nil
}
