package main

// The question as a window of its own (WebView2), and what Windows is needed for.

import (
	_ "embed"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	webview "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

//go:embed page.html
var page string

var (
	user32              = windows.NewLazySystemDLL("user32.dll")
	shell32             = windows.NewLazySystemDLL("shell32.dll")
	setDPIAwareness     = user32.NewProc("SetProcessDpiAwarenessContext")
	dpiForWindow        = user32.NewProc("GetDpiForWindow")
	foregroundWindow    = user32.NewProc("GetForegroundWindow")
	setForegroundWindow = user32.NewProc("SetForegroundWindow")
	monitorFromWindow   = user32.NewProc("MonitorFromWindow")
	monitorInfo         = user32.NewProc("GetMonitorInfoW")
	setWindowPos        = user32.NewProc("SetWindowPos")
	sendMessage         = user32.NewProc("SendMessageW")
	postMessage         = user32.NewProc("PostMessageW")
	enumWindows         = user32.NewProc("EnumWindows")
	isWindowVisible     = user32.NewProc("IsWindowVisible")
	windowThread        = user32.NewProc("GetWindowThreadProcessId")
	extractIcon         = shell32.NewProc("ExtractIconExW")
	shellExecute        = shell32.NewProc("ShellExecuteW")
)

const (
	width, height = 540, 330 // of the page, at 96 dpi
	wmClose       = 0x0010
	wmSetIcon     = 0x0080
)

func init() {
	runtime.LockOSThread()
	setDPIAwareness.Call(^uintptr(3)) // per monitor v2
}

// openWindow shows the question until it is closed.
func openWindow(u *updater, icon string, pid int, again <-chan struct{}) {
	before, _, _ := foregroundWindow.Call() // usually the program this one belongs to: the question comes on the same screen
	w := webview.NewWithOptions(webview.WebViewOptions{
		DataPath:      filepath.Join(os.Getenv("LOCALAPPDATA"), "fastvideo-update", "webview"),
		AutoFocus:     true,
		WindowOptions: webview.WindowOptions{Title: "Update · " + u.name, Width: width, Height: height},
	})
	if w == nil {
		log.Print("the question cannot be shown: no WebView2 runtime")
		return
	}
	window := uintptr(w.Window())
	place(w, window, before)
	setIcon(window, icon)
	w.Bind("updState", func() state { return u.state() })
	w.Bind("updAsk", u.setAsk)
	w.Bind("updInstall", func() {
		u.install(func(path string) error { return startSetup(window, path, u.elevated) }, func() {
			if pid != 0 {
				closeProgram(pid)
			}
			time.Sleep(1500 * time.Millisecond) // the last words can be read; the other program is closing meanwhile
			os.Exit(0)
		})
	})
	w.Bind("updClose", func() {
		u.stopDownload()
		postMessage.Call(window, wmClose, 0, 0)
	})
	w.Bind("updCancel", u.stopDownload)
	w.Bind("updNotes", func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.release != nil && u.release.Notes != "" {
			open(window, "open", u.release.Notes)
		}
	})
	w.SetHtml(page)
	closed := make(chan struct{})
	go func() {
		for {
			select {
			case <-again: // asked for while it is open
				setForegroundWindow.Call(window)
			case <-closed:
				return
			}
		}
	}()
	w.Run()
	close(closed)
	u.stopDownload() // closed with the X
}

// place: in the middle of the screen where the user is, above the other windows but not staying there.
func place(w webview.WebView, window, before uintptr) {
	type info struct {
		size          uint32
		monitor, work windows.Rect
		flags         uint32
	}
	const nearest, topmost, notTopmost, noSize = 2, ^uintptr(0), ^uintptr(1), 1
	screen, _, _ := monitorFromWindow.Call(before, nearest)
	area := info{}
	area.size = uint32(unsafe.Sizeof(area))
	monitorInfo.Call(screen, uintptr(unsafe.Pointer(&area)))
	setWindowPos.Call(window, 0, uintptr(area.work.Left), uintptr(area.work.Top), 0, 0, noSize) // first there: it may have another scale
	dpi, _, _ := dpiForWindow.Call(window)
	if dpi == 0 {
		dpi = 96
	}
	w.SetSize(int(width*dpi/96), int(height*dpi/96), webview.HintFixed)
	var own windows.Rect
	user32.NewProc("GetWindowRect").Call(window, uintptr(unsafe.Pointer(&own)))
	x := area.work.Left + max(0, (area.work.Right-area.work.Left-(own.Right-own.Left))/2)
	y := area.work.Top + max(0, (area.work.Bottom-area.work.Top-(own.Bottom-own.Top))/2)
	setWindowPos.Call(window, topmost, uintptr(x), uintptr(y), 0, 0, noSize)
	setWindowPos.Call(window, notTopmost, uintptr(x), uintptr(y), 0, 0, noSize)
	setForegroundWindow.Call(window)
}

func setIcon(window uintptr, file string) {
	path, err := windows.UTF16PtrFromString(file)
	if err != nil || file == "" {
		return
	}
	var large, small uintptr
	extractIcon.Call(uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&large)), uintptr(unsafe.Pointer(&small)), 1)
	if large != 0 {
		sendMessage.Call(window, wmSetIcon, 1, large)
	}
	if small != 0 {
		sendMessage.Call(window, wmSetIcon, 0, small)
	}
}

func open(window uintptr, verb, target string) uintptr {
	v, _ := windows.UTF16PtrFromString(verb)
	t, _ := windows.UTF16PtrFromString(target)
	code, _, _ := shellExecute.Call(window, uintptr(unsafe.Pointer(v)), uintptr(unsafe.Pointer(t)), 0, 0, windows.SW_SHOWNORMAL)
	return code
}

// startSetup returns when Windows has been told yes or no.
func startSetup(window uintptr, path string, elevated bool) error {
	verb := "open"
	if elevated {
		verb = "runas"
	}
	switch code := open(window, verb, path); {
	case code == 5:
		return errors.New("the Windows confirmation was refused, nothing was installed")
	case code <= 32:
		return fmt.Errorf("Windows could not start the setup (code %d)", code)
	}
	return nil
}

func lockedOpen(path string) (*os.File, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

func waitForProcess(pid int) {
	if process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid)); err == nil {
		windows.WaitForSingleObject(process, windows.INFINITE)
	}
}

// closeProgram asks the visible windows of the program to close, like a click on the X.
func closeProgram(pid int) {
	enumWindows.Call(windows.NewCallback(func(window, _ uintptr) uintptr {
		var owner uint32
		windowThread.Call(window, uintptr(unsafe.Pointer(&owner)))
		if visible, _, _ := isWindowVisible.Call(window); visible != 0 && owner == uint32(pid) {
			postMessage.Call(window, wmClose, 0, 0)
		}
		return 1
	}), 0)
}
