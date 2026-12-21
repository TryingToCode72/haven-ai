//go:build windows

package main

import (
	"log"
	"path/filepath"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

var (
	user32                  = windows.NewLazySystemDLL("user32.dll")
	dwmapi                  = windows.NewLazySystemDLL("dwmapi.dll")
	procMessageBox          = user32.NewProc("MessageBoxW")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	procShowWindow          = user32.NewProc("ShowWindow")
	procIsIconic            = user32.NewProc("IsIconic")
	procDwmSetWindowAttr    = dwmapi.NewProc("DwmSetWindowAttribute")
	procGetSystemMetrics    = user32.NewProc("GetSystemMetrics")
)

func fatal(msg string) {
	t, _ := windows.UTF16PtrFromString("Haven")
	m, _ := windows.UTF16PtrFromString(msg)
	procMessageBox.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x10)
	log.Fatal(msg)
}

func setDarkTitleBar(hwnd uintptr, dark bool) {
	v := int32(0)
	if dark {
		v = 1
	}
	// DWMWA_USE_IMMERSIVE_DARK_MODE = 20 (Windows 10 20H1+ / 11)
	procDwmSetWindowAttr.Call(hwnd, 20, uintptr(unsafe.Pointer(&v)), 4)
	// DWMWA_CAPTION_COLOR = 35 (Windows 11): match the app's sidebar colour
	col := uint32(0x00F7F7F8) // COLORREF is 0x00BBGGRR
	if dark {
		col = 0x00171310
	}
	procDwmSetWindowAttr.Call(hwnd, 35, uintptr(unsafe.Pointer(&col)), 4)
}

// runWindow shows Haven in its own window. It returns false if the WebView2
// runtime isn't available, so the caller can fall back to the web browser.
func runWindow(app *App, url string) bool {
	sw, _, _ := procGetSystemMetrics.Call(0) // SM_CXSCREEN
	sh, _, _ := procGetSystemMetrics.Call(1) // SM_CYSCREEN
	w, h := uint(1280), uint(840)
	if sw > 0 && uint(sw)*9/10 < w {
		w = uint(sw) * 9 / 10
	}
	if sh > 0 && uint(sh)*85/100 < h {
		h = uint(sh) * 85 / 100
	}
	wv := webview2.NewWithOptions(webview2.WebViewOptions{
		DataPath:  filepath.Join(app.dataDir, "webview"),
		AutoFocus: true,
		WindowOptions: webview2.WindowOptions{
			Title: "Haven", Width: w, Height: h, IconId: 1, Center: true,
		},
	})
	if wv == nil {
		log.Printf("WebView2 not available, using the browser")
		return false
	}
	defer wv.Destroy()
	hwnd := uintptr(wv.Window())
	dialogOwner = hwnd
	wv.SetSize(820, 560, webview2.HintMin)
	app.onTheme = func(dark bool) { wv.Dispatch(func() { setDarkTitleBar(hwnd, dark) }) }
	app.onFocus = func() {
		wv.Dispatch(func() {
			if r, _, _ := procIsIconic.Call(hwnd); r != 0 {
				procShowWindow.Call(hwnd, 9) // SW_RESTORE
			}
			procSetForegroundWindow.Call(hwnd)
		})
	}
	app.onQuit = func() { wv.Terminate() }
	wv.Navigate(url)
	wv.Run()
	return true
}
