// The program window: the setup page in a WebView2 window. Closing it ends the program and, through the job
// object, every media process.
package main

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"syscall"
	"unsafe"

	webview "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

const windowTitle = "FastVideo OMT LANshare"

var (
	user32          = windows.NewLazySystemDLL("user32.dll")
	findWindow      = user32.NewProc("FindWindowW")
	showWindow      = user32.NewProc("ShowWindow")
	setForeground   = user32.NewProc("SetForegroundWindow")
	setDPIAwareness = user32.NewProc("SetProcessDpiAwarenessContext")
	dpiForSystem    = user32.NewProc("GetDpiForSystem")
	getWindowRect   = user32.NewProc("GetWindowRect")
	setWindowPos    = user32.NewProc("SetWindowPos")
	systemInfo      = user32.NewProc("SystemParametersInfoW")
	postMessage     = user32.NewProc("PostMessageW")
)

var programWindow atomic.Uintptr

// closeProgram is the click on the X of the program window.
func closeProgram() {
	const wmClose = 0x10
	postMessage.Call(programWindow.Load(), wmClose, 0, 0)
}

func init() { runtime.LockOSThread() } // the window belongs to the main thread

// hidden keeps the console programs we start (media, netsh) from opening their own windows.
func hidden(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
}

// alreadyOpen brings the window of a running program to the front instead of starting a second one.
func alreadyOpen() bool {
	name, _ := windows.UTF16PtrFromString("FastVideoBrowser2-window")
	_, err := windows.CreateMutex(nil, false, name) // held until the program ends
	if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return false
	}
	class, _ := windows.UTF16PtrFromString("webview")
	title, _ := windows.UTF16PtrFromString(windowTitle)
	if window, _, _ := findWindow.Call(uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title))); window != 0 {
		showWindow.Call(window, windows.SW_RESTORE)
		setForeground.Call(window)
	}
	return true
}

func messageBox(text string) {
	body, _ := windows.UTF16PtrFromString(text)
	title, _ := windows.UTF16PtrFromString(windowTitle)
	windows.MessageBox(0, body, title, windows.MB_OK|windows.MB_ICONINFORMATION)
}

// center puts the window in the middle of the screen's free area (without the task bar).
func center(window uintptr) {
	var screen, own windows.Rect
	const getWorkArea, keepSizeAndOrder = 0x30, 0x1 | 0x4
	systemInfo.Call(getWorkArea, 0, uintptr(unsafe.Pointer(&screen)), 0)
	getWindowRect.Call(window, uintptr(unsafe.Pointer(&own)))
	x := screen.Left + max(0, (screen.Right-screen.Left-(own.Right-own.Left))/2)
	y := screen.Top + max(0, (screen.Bottom-screen.Top-(own.Bottom-own.Top))/2)
	setWindowPos.Call(window, 0, uintptr(x), uintptr(y), 0, 0, keepSizeAndOrder)
}

// showProgram returns when the user closes the program.
func showProgram(port int, data string) {
	setDPIAwareness.Call(^uintptr(3)) // per monitor v2, so the page is sharp on scaled screens
	dpi, _, _ := dpiForSystem.Call()
	if dpi == 0 {
		dpi = 96
	}
	url := fmt.Sprintf("http://localhost:%d/setup", port)
	width, height := int(820*dpi/96), int(800*dpi/96)
	w := webview.NewWithOptions(webview.WebViewOptions{
		DataPath:  filepath.Join(data, "webview"),
		AutoFocus: true,
		WindowOptions: webview.WindowOptions{
			Title: windowTitle, Width: uint(width), Height: uint(height), IconId: 1,
		},
	})
	if w == nil { // no WebView2 runtime
		open := exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
		hidden(open)
		open.Start()
		messageBox("FastVideo OMT LANshare is running and was opened in your web browser.\n\nPress OK to stop it.")
		return
	}
	defer w.Destroy()
	programWindow.Store(uintptr(w.Window()))
	w.SetSize(width, height, webview.HintFixed)
	center(uintptr(w.Window()))
	w.Navigate(url)
	w.Run()
}
