//go:build windows

package helper

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// The Win32 calls the helper's windows need. golang.org/x/sys wraps none of
// user32's window functions; the DLLs load from System32 only.
var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	dwmapi   = windows.NewLazySystemDLL("dwmapi.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procRegisterClassExW              = user32.NewProc("RegisterClassExW")
	procCreateWindowExW               = user32.NewProc("CreateWindowExW")
	procDefWindowProcW                = user32.NewProc("DefWindowProcW")
	procDestroyWindow                 = user32.NewProc("DestroyWindow")
	procGetMessageW                   = user32.NewProc("GetMessageW")
	procTranslateMessage              = user32.NewProc("TranslateMessage")
	procDispatchMessageW              = user32.NewProc("DispatchMessageW")
	procPostMessageW                  = user32.NewProc("PostMessageW")
	procSendMessageTimeoutW           = user32.NewProc("SendMessageTimeoutW")
	procPostQuitMessage               = user32.NewProc("PostQuitMessage")
	procShowWindow                    = user32.NewProc("ShowWindow")
	procSetWindowPos                  = user32.NewProc("SetWindowPos")
	procSetWindowTextW                = user32.NewProc("SetWindowTextW")
	procIsWindowVisible               = user32.NewProc("IsWindowVisible")
	procIsIconic                      = user32.NewProc("IsIconic")
	procGetWindowLongW                = user32.NewProc("GetWindowLongW")
	procGetWindowRect                 = user32.NewProc("GetWindowRect")
	procGetClientRect                 = user32.NewProc("GetClientRect")
	procInvalidateRect                = user32.NewProc("InvalidateRect")
	procBeginPaint                    = user32.NewProc("BeginPaint")
	procEndPaint                      = user32.NewProc("EndPaint")
	procFillRect                      = user32.NewProc("FillRect")
	procDrawTextW                     = user32.NewProc("DrawTextW")
	procGetDC                         = user32.NewProc("GetDC")
	procReleaseDC                     = user32.NewProc("ReleaseDC")
	procSetTimer                      = user32.NewProc("SetTimer")
	procLoadCursorW                   = user32.NewProc("LoadCursorW")
	procSetCursor                     = user32.NewProc("SetCursor")
	procGetCursorPos                  = user32.NewProc("GetCursorPos")
	procScreenToClient                = user32.NewProc("ScreenToClient")
	procSystemParametersInfoW         = user32.NewProc("SystemParametersInfoW")
	procGetDpiForWindow               = user32.NewProc("GetDpiForWindow")
	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	procAdjustWindowRectEx            = user32.NewProc("AdjustWindowRectEx")
	procSetForegroundWindow           = user32.NewProc("SetForegroundWindow")
	procCreateSolidBrush              = gdi32.NewProc("CreateSolidBrush")
	procCreateFontW                   = gdi32.NewProc("CreateFontW")
	procSelectObject                  = gdi32.NewProc("SelectObject")
	procDeleteObject                  = gdi32.NewProc("DeleteObject")
	procSetTextColor                  = gdi32.NewProc("SetTextColor")
	procSetBkMode                     = gdi32.NewProc("SetBkMode")
	procRoundRect                     = gdi32.NewProc("RoundRect")
	procGetStockObject                = gdi32.NewProc("GetStockObject")
	procDwmGetWindowAttribute         = dwmapi.NewProc("DwmGetWindowAttribute")
	procDwmSetWindowAttribute         = dwmapi.NewProc("DwmSetWindowAttribute")
	procGetModuleHandleW              = kernel32.NewProc("GetModuleHandleW")
)

const (
	wsPopup          = 0x80000000
	wsCaption        = 0x00C00000
	wsSysMenu        = 0x00080000
	wsExTopmost      = 0x00000008
	wsExToolWindow   = 0x00000080
	wsExAppWindow    = 0x00040000
	wsExNoActivate   = 0x08000000
	csHRedraw        = 0x2
	csVRedraw        = 0x1
	swHide           = 0
	swShowNoActivate = 4
	swShow           = 5
	swpNoSize        = 0x1
	swpNoMove        = 0x2
	swpNoActivate    = 0x10
	swpShowWindow    = 0x40

	wmDestroy       = 0x0002
	wmPaint         = 0x000F
	wmClose         = 0x0010
	wmEraseBkgnd    = 0x0014
	wmSetCursor     = 0x0020
	wmMouseActivate = 0x0021
	wmDisplayChange = 0x007E
	wmTimer         = 0x0113
	wmLButtonUp     = 0x0202
	wmDpiChanged    = 0x02E0
	wmApp           = 0x8000
	wmShow          = wmApp + 1 // apply the screen stored by Show
	wmQuit          = wmApp + 2 // end the helper's windows
	maNoActivate    = 3

	smtoAbortIfHung = 0x2
	spiGetWorkArea  = 0x30
	idcArrow        = 32512
	idcHand         = 32649
	nullPen         = 8
	bkTransparent   = 1

	dtCenter      = 0x1
	dtVCenter     = 0x4
	dtWordBreak   = 0x10
	dtSingleLine  = 0x20
	dtCalcRect    = 0x400
	dtNoPrefix    = 0x800
	dtEndEllipsis = 0x8000

	dwmwaUseImmersiveDarkMode = 20
	dwmwaCloaked              = 14
	dwmwaCornerPreference     = 33
	dwmwcpRound               = 2

	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2
	dpiPerMonitorV2 = ^uintptr(3) // (DPI_AWARENESS_CONTEXT)-4
	// HWND_TOPMOST
	hwndTopmost = ^uintptr(0) // (HWND)-1

	gwlExStyle = -20
)

type rect struct{ Left, Top, Right, Bottom int32 }

type point struct{ X, Y int32 }

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type msg struct {
	Hwnd     uintptr
	Message  uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	Pt       point
	LPrivate uint32
}

type paintStruct struct {
	Hdc       uintptr
	Erase     int32
	Paint     rect
	Restore   int32
	IncUpdate int32
	Reserved  [32]byte
}

// rgb is a COLORREF (0x00BBGGRR) from #RRGGBB.
func rgb(hex uint32) uintptr {
	r, g, b := hex>>16&0xff, hex>>8&0xff, hex&0xff
	return uintptr(b<<16 | g<<8 | r)
}

// The brand palette agreed with gi-ui-1 (brand-summary.md).
var (
	colorGround = rgb(0x121513)
	colorText   = rgb(0xEEEADE)
	colorAction = rgb(0xD4BD8F)
)

func utf16(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		p, _ = windows.UTF16PtrFromString("")
	}
	return p
}

func ptr[T any](v *T) uintptr { return uintptr(unsafe.Pointer(v)) }

// scale converts 96-dpi pixels to the window's dpi.
func scale(px int32, dpi uint32) int32 { return px * int32(dpi) / 96 }

func windowDPI(hwnd uintptr) uint32 {
	if procGetDpiForWindow.Find() != nil {
		return 96
	}
	d, _, _ := procGetDpiForWindow.Call(hwnd)
	if d == 0 {
		return 96
	}
	return uint32(d)
}

// newFont makes "Segoe UI" at pt points for dpi; weight 400 or 600.
func newFont(pt int32, weight int32, dpi uint32) uintptr {
	h := -pt * int32(dpi) / 72
	f, _, _ := procCreateFontW.Call(uintptr(h), 0, 0, 0, uintptr(weight), 0, 0, 0,
		1 /* DEFAULT_CHARSET */, 0, 0, 5 /* CLEARTYPE_QUALITY */, 0, ptr(utf16("Segoe UI")))
	return f
}

// textSize measures one text in a font: single line, or wrapped at width.
func textSize(hwnd, font uintptr, s string, width int32) (int32, int32) {
	dc, _, _ := procGetDC.Call(hwnd)
	if dc == 0 {
		return 0, 0
	}
	defer procReleaseDC.Call(hwnd, dc)
	old, _, _ := procSelectObject.Call(dc, font)
	defer procSelectObject.Call(dc, old)
	r := rect{Right: width}
	flags := uintptr(dtCalcRect | dtNoPrefix)
	if width > 0 {
		flags |= dtWordBreak
	} else {
		flags |= dtSingleLine
	}
	procDrawTextW.Call(dc, ptr(utf16(s)), ^uintptr(0), ptr(&r), flags)
	return r.Right - r.Left, r.Bottom - r.Top
}

func drawText(dc uintptr, font uintptr, color uintptr, s string, r rect, flags uintptr) {
	old, _, _ := procSelectObject.Call(dc, font)
	procSetTextColor.Call(dc, color)
	procSetBkMode.Call(dc, bkTransparent)
	procDrawTextW.Call(dc, ptr(utf16(s)), ^uintptr(0), ptr(&r), flags|dtNoPrefix)
	procSelectObject.Call(dc, old)
}

func fill(dc uintptr, r rect, color uintptr) {
	b, _, _ := procCreateSolidBrush.Call(color)
	procFillRect.Call(dc, ptr(&r), b)
	procDeleteObject.Call(b)
}

func roundButton(dc uintptr, r rect, color uintptr, radius int32) {
	b, _, _ := procCreateSolidBrush.Call(color)
	pen, _, _ := procGetStockObject.Call(nullPen)
	oldB, _, _ := procSelectObject.Call(dc, b)
	oldP, _, _ := procSelectObject.Call(dc, pen)
	procRoundRect.Call(dc, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom), uintptr(radius), uintptr(radius))
	procSelectObject.Call(dc, oldP)
	procSelectObject.Call(dc, oldB)
	procDeleteObject.Call(b)
}

func (r rect) contains(x, y int32) bool {
	return x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom
}

func workArea() rect {
	var r rect
	procSystemParametersInfoW.Call(spiGetWorkArea, 0, ptr(&r), 0)
	return r
}

// cursorIn reports whether the mouse is over r in hwnd's client area.
func cursorIn(hwnd uintptr, r rect) bool {
	var p point
	procGetCursorPos.Call(ptr(&p))
	procScreenToClient.Call(hwnd, ptr(&p))
	return r.contains(p.X, p.Y)
}

func lparamXY(lp uintptr) (int32, int32) {
	return int32(int16(lp & 0xffff)), int32(int16(lp >> 16 & 0xffff))
}
