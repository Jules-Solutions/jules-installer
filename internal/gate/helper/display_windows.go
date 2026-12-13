//go:build windows

package helper

import (
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

// winDisplay shows the banner and the "Jules war verbunden" window. Its
// windows live on one locked OS thread with their message loop; Show hands
// the screen over and waits (bounded) until that thread applied it.
type winDisplay struct {
	actions chan<- Action

	mu      sync.Mutex
	pending Rendered // what Show asked for, applied on the UI thread

	// UI thread only, after start:
	banner, notice uintptr
	bannerText     *RenderedBanner
	noticeText     *RenderedNotice
	bannerButton   rect // client coordinates of "Trennen"
	noticeButton   rect // client coordinates of "Schliessen"
	// closed is the notice she closed last. The same notice is not shown again:
	// a poll that raced her click would bring it back for a second, until
	// her acknowledgment reaches the gate. A different notice shows.
	closed  *RenderedNotice
	closing bool

	done chan struct{} // closed when the UI thread ends
}

// The windows' procedures reach the one display through this variable:
// a process has one helper and one display.
var (
	current     atomic.Pointer[winDisplay]
	procsOnce   sync.Once
	bannerProc  uintptr
	noticeProc  uintptr
	classErr    error
	bannerClass = utf16("JulesSupportGateBanner")
	noticeClass = utf16("JulesSupportGateNotice")
)

// showWait bounds how long Show waits for the UI thread. A hung UI thread
// then stops acknowledging the banner, and the gate closes after its grace.
const showWaitMillis = 2000

// newWinDisplay starts the UI thread, registers the window classes and
// creates the banner window, hidden. Her clicks go to actions; a send never
// blocks the UI thread (a click while the channel is full is dropped, and
// she can click again).
func newWinDisplay(actions chan<- Action) (*winDisplay, error) {
	d := &winDisplay{actions: actions, done: make(chan struct{})}
	if !current.CompareAndSwap(nil, d) {
		return nil, errors.New("the helper's display already runs")
	}
	ready := make(chan error, 1)
	go d.run(ready)
	if err := <-ready; err != nil {
		return nil, err
	}
	return d, nil
}

func (d *winDisplay) run(ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(d.done)
	defer current.Store(nil)
	if procSetProcessDpiAwarenessContext.Find() == nil {
		procSetProcessDpiAwarenessContext.Call(dpiPerMonitorV2)
	}
	if err := registerClasses(); err != nil {
		ready <- err
		return
	}
	inst, _, _ := procGetModuleHandleW.Call(0)
	h, _, err := procCreateWindowExW.Call(wsExTopmost|wsExToolWindow|wsExNoActivate,
		ptr(bannerClass), ptr(utf16("")), wsPopup, 0, 0, 1, 1, 0, 0, inst, 0)
	if h == 0 {
		ready <- fmt.Errorf("create the banner: %w", err)
		return
	}
	d.banner = h
	pref := uint32(dwmwcpRound)
	procDwmSetWindowAttribute.Call(h, dwmwaCornerPreference, ptr(&pref), unsafe.Sizeof(pref))
	procSetTimer.Call(h, 1, 2000, 0) // re-assert topmost every 2 s while shown
	ready <- nil

	var m msg
	for {
		r, _, _ := procGetMessageW.Call(ptr(&m), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		procTranslateMessage.Call(ptr(&m))
		procDispatchMessageW.Call(ptr(&m))
	}
}

func registerClasses() error {
	procsOnce.Do(func() {
		bannerProc = syscall.NewCallback(bannerWndProc)
		noticeProc = syscall.NewCallback(noticeWndProc)
		inst, _, _ := procGetModuleHandleW.Call(0)
		arrow, _, _ := procLoadCursorW.Call(0, idcArrow)
		for _, c := range []struct {
			name *uint16
			proc uintptr
		}{{bannerClass, bannerProc}, {noticeClass, noticeProc}} {
			wc := wndClassEx{Style: csHRedraw | csVRedraw, WndProc: c.proc, Instance: inst, Cursor: arrow, ClassName: c.name}
			wc.Size = uint32(unsafe.Sizeof(wc))
			if a, _, err := procRegisterClassExW.Call(ptr(&wc)); a == 0 {
				classErr = fmt.Errorf("register a window class: %w", err)
				return
			}
		}
	})
	return classErr
}

// Show applies a screen on the UI thread and returns once it is applied, or
// after showWaitMillis.
func (d *winDisplay) Show(r Rendered) {
	d.mu.Lock()
	d.pending = r
	d.mu.Unlock()
	var res uintptr
	procSendMessageTimeoutW.Call(d.banner, wmShow, 0, 0, smtoAbortIfHung, showWaitMillis, ptr(&res))
}

// BannerAcknowledged: the banner is visible, topmost, not minimized, not
// cloaked (on another virtual desktop) and on the screen.
func (d *winDisplay) BannerAcknowledged() bool {
	h := d.banner
	if v, _, _ := procIsWindowVisible.Call(h); v == 0 {
		return false
	}
	if i, _, _ := procIsIconic.Call(h); i != 0 {
		return false
	}
	gwl := gwlExStyle
	if ex, _, _ := procGetWindowLongW.Call(h, uintptr(gwl)); ex&wsExTopmost == 0 {
		return false
	}
	var cloaked uint32
	if r, _, _ := procDwmGetWindowAttribute.Call(h, dwmwaCloaked, ptr(&cloaked), unsafe.Sizeof(cloaked)); r == 0 && cloaked != 0 {
		return false
	}
	var w rect
	procGetWindowRect.Call(h, ptr(&w))
	wa := workArea()
	return w.Right > w.Left && w.Bottom > w.Top && w.Left < wa.Right && w.Right > wa.Left && w.Top < wa.Bottom && w.Bottom > wa.Top
}

// Close ends the UI thread and its windows.
func (d *winDisplay) Close() {
	procPostMessageW.Call(d.banner, wmQuit, 0, 0)
	<-d.done
}

func (d *winDisplay) send(a Action) {
	select {
	case d.actions <- a:
	default:
	}
}

// --- the UI thread ----------------------------------------------------------

func (d *winDisplay) apply() {
	d.mu.Lock()
	r := d.pending
	d.mu.Unlock()

	if r.Banner == nil {
		d.bannerText = nil
		procShowWindow.Call(d.banner, swHide)
	} else {
		changed := d.bannerText == nil || *d.bannerText != *r.Banner
		b := *r.Banner
		d.bannerText = &b
		if changed {
			// Its title is the line, from the catalog, for whatever reads
			// window titles (a screen reader); it has no caption to show it.
			procSetWindowTextW.Call(d.banner, ptr(utf16(b.Line)))
			d.layoutBanner()
			procInvalidateRect.Call(d.banner, 0, 1)
		}
		procShowWindow.Call(d.banner, swShowNoActivate)
		d.topmost()
	}

	if r.Notice == nil {
		d.closed = nil
		if d.notice != 0 {
			h := d.notice
			d.notice, d.noticeText = 0, nil
			procDestroyWindow.Call(h)
		}
		return
	}
	if d.noticeText != nil && reflect.DeepEqual(*d.noticeText, *r.Notice) {
		return
	}
	if d.closed != nil {
		if reflect.DeepEqual(*d.closed, *r.Notice) {
			return
		}
		d.closed = nil
	}
	n := *r.Notice
	n.Lines = append([]string(nil), r.Notice.Lines...)
	d.noticeText = &n
	if d.notice == 0 {
		inst, _, _ := procGetModuleHandleW.Call(0)
		h, _, _ := procCreateWindowExW.Call(wsExAppWindow|wsExTopmost, ptr(noticeClass), ptr(utf16(n.Title)),
			wsCaption|wsSysMenu, 0, 0, 1, 1, 0, 0, inst, 0)
		if h == 0 {
			d.noticeText = nil
			return
		}
		d.notice = h
		dark := uint32(1)
		procDwmSetWindowAttribute.Call(h, dwmwaUseImmersiveDarkMode, ptr(&dark), unsafe.Sizeof(dark))
		d.layoutNotice()
		procShowWindow.Call(h, swShow)
		procSetForegroundWindow.Call(h)
		return
	}
	procSetWindowTextW.Call(d.notice, ptr(utf16(n.Title)))
	d.layoutNotice()
	procInvalidateRect.Call(d.notice, 0, 1)
}

func (d *winDisplay) topmost() {
	procSetWindowPos.Call(d.banner, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate|swpShowWindow)
}

// Banner layout (96-dpi pixels): 44 high, 16 padding, the line, 20 gap, the
// button with 14 padding; centered at the top of the primary work area, 8
// below its top.
func (d *winDisplay) layoutBanner() {
	if d.bannerText == nil {
		return
	}
	dpi := windowDPI(d.banner)
	font := newFont(11, 400, dpi)
	bold := newFont(11, 600, dpi)
	defer procDeleteObject.Call(font)
	defer procDeleteObject.Call(bold)
	lw, _ := textSize(d.banner, font, d.bannerText.Line, 0)
	aw, _ := textSize(d.banner, bold, d.bannerText.Action, 0)
	h := scale(44, dpi)
	pad, gap, bpad := scale(16, dpi), scale(20, dpi), scale(14, dpi)
	w := pad + lw + gap + aw + 2*bpad + scale(6, dpi)
	wa := workArea()
	x := wa.Left + (wa.Right-wa.Left-w)/2
	y := wa.Top + scale(8, dpi)
	bh := h - 2*scale(7, dpi)
	d.bannerButton = rect{Left: w - scale(6, dpi) - aw - 2*bpad, Top: scale(7, dpi), Right: w - scale(6, dpi), Bottom: scale(7, dpi) + bh}
	procSetWindowPos.Call(d.banner, hwndTopmost, uintptr(x), uintptr(y), uintptr(w), uintptr(h), swpNoActivate)
}

func (d *winDisplay) paintBanner(hwnd uintptr) {
	var ps paintStruct
	dc, _, _ := procBeginPaint.Call(hwnd, ptr(&ps))
	defer procEndPaint.Call(hwnd, ptr(&ps))
	var c rect
	procGetClientRect.Call(hwnd, ptr(&c))
	fill(dc, c, colorGround)
	if d.bannerText == nil {
		return
	}
	dpi := windowDPI(hwnd)
	font := newFont(11, 400, dpi)
	bold := newFont(11, 600, dpi)
	defer procDeleteObject.Call(font)
	defer procDeleteObject.Call(bold)
	line := c
	line.Left += scale(16, dpi)
	line.Right = d.bannerButton.Left - scale(8, dpi)
	drawText(dc, font, colorText, d.bannerText.Line, line, dtSingleLine|dtVCenter|dtEndEllipsis)
	roundButton(dc, d.bannerButton, colorAction, scale(8, dpi))
	drawText(dc, bold, colorGround, d.bannerText.Action, d.bannerButton, dtSingleLine|dtVCenter|dtCenter)
}

// Notice layout (96-dpi pixels): 420 wide client area, 24 padding, the
// intro wrapped, each line, 20 gap, the button right-aligned.
func (d *winDisplay) layoutNotice() {
	if d.noticeText == nil || d.notice == 0 {
		return
	}
	dpi := windowDPI(d.notice)
	font := newFont(11, 400, dpi)
	bold := newFont(11, 600, dpi)
	defer procDeleteObject.Call(font)
	defer procDeleteObject.Call(bold)
	pad := scale(24, dpi)
	cw := scale(420, dpi)
	inner := cw - 2*pad
	_, ih := textSize(d.notice, font, d.noticeText.Intro, inner)
	y := pad + ih + scale(10, dpi)
	for _, l := range d.noticeText.Lines {
		_, lh := textSize(d.notice, bold, l, inner)
		y += lh + scale(4, dpi)
	}
	y += scale(16, dpi)
	bw, _ := textSize(d.notice, bold, d.noticeText.Close, 0)
	bw += 2 * scale(18, dpi)
	bh := scale(34, dpi)
	d.noticeButton = rect{Left: cw - pad - bw, Top: y, Right: cw - pad, Bottom: y + bh}
	ch := y + bh + pad
	r := rect{Right: cw, Bottom: ch}
	procAdjustWindowRectEx.Call(ptr(&r), wsCaption|wsSysMenu, 0, wsExAppWindow|wsExTopmost)
	w, h := r.Right-r.Left, r.Bottom-r.Top
	wa := workArea()
	x := wa.Left + (wa.Right-wa.Left-w)/2
	top := wa.Top + (wa.Bottom-wa.Top-h)/3
	procSetWindowPos.Call(d.notice, 0, uintptr(x), uintptr(top), uintptr(w), uintptr(h), swpNoActivate)
}

func (d *winDisplay) paintNotice(hwnd uintptr) {
	var ps paintStruct
	dc, _, _ := procBeginPaint.Call(hwnd, ptr(&ps))
	defer procEndPaint.Call(hwnd, ptr(&ps))
	var c rect
	procGetClientRect.Call(hwnd, ptr(&c))
	fill(dc, c, colorGround)
	if d.noticeText == nil {
		return
	}
	dpi := windowDPI(hwnd)
	font := newFont(11, 400, dpi)
	bold := newFont(11, 600, dpi)
	defer procDeleteObject.Call(font)
	defer procDeleteObject.Call(bold)
	pad := scale(24, dpi)
	inner := c.Right - 2*pad
	_, ih := textSize(hwnd, font, d.noticeText.Intro, inner)
	drawText(dc, font, colorText, d.noticeText.Intro, rect{Left: pad, Top: pad, Right: pad + inner, Bottom: pad + ih}, dtWordBreak)
	y := pad + ih + scale(10, dpi)
	for _, l := range d.noticeText.Lines {
		_, lh := textSize(hwnd, bold, l, inner)
		drawText(dc, bold, colorText, l, rect{Left: pad, Top: y, Right: pad + inner, Bottom: y + lh}, dtWordBreak)
		y += lh + scale(4, dpi)
	}
	roundButton(dc, d.noticeButton, colorAction, scale(8, dpi))
	drawText(dc, bold, colorGround, d.noticeText.Close, d.noticeButton, dtSingleLine|dtVCenter|dtCenter)
}

// closeNotice: she closed the window. It acknowledges the visits it showed.
func (d *winDisplay) closeNotice() {
	if d.notice == 0 {
		return
	}
	count := 0
	if d.noticeText != nil {
		count = d.noticeText.Count
		c := *d.noticeText
		c.Lines = append([]string(nil), d.noticeText.Lines...)
		d.closed = &c
	}
	h := d.notice
	d.notice, d.noticeText = 0, nil
	procDestroyWindow.Call(h)
	d.send(Action{Kind: ActNoticeClosed, Count: count})
}

func bannerWndProc(hwnd, m, wp, lp uintptr) uintptr {
	d := current.Load()
	if d == nil {
		r, _, _ := procDefWindowProcW.Call(hwnd, m, wp, lp)
		return r
	}
	switch m {
	case wmShow:
		d.apply()
		return 1
	case wmQuit:
		d.closing = true
		if d.notice != 0 {
			procDestroyWindow.Call(d.notice)
			d.notice = 0
		}
		procDestroyWindow.Call(hwnd)
		return 0
	case wmClose:
		if !d.closing {
			return 0 // the banner is not closed by Alt+F4: Trennen is her way
		}
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	case wmPaint:
		d.paintBanner(hwnd)
		return 0
	case wmEraseBkgnd:
		return 1
	case wmMouseActivate:
		return maNoActivate
	case wmSetCursor:
		if cursorIn(hwnd, d.bannerButton) {
			hand, _, _ := procLoadCursorW.Call(0, idcHand)
			procSetCursor.Call(hand)
			return 1
		}
	case wmLButtonUp:
		x, y := lparamXY(lp)
		if d.bannerButton.contains(x, y) {
			d.send(Action{Kind: ActTrennen})
		}
		return 0
	case wmTimer:
		if v, _, _ := procIsWindowVisible.Call(hwnd); v != 0 {
			d.topmost()
		}
		return 0
	case wmDpiChanged, wmDisplayChange:
		d.layoutBanner()
		procInvalidateRect.Call(hwnd, 0, 1)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, m, wp, lp)
	return r
}

func noticeWndProc(hwnd, m, wp, lp uintptr) uintptr {
	d := current.Load()
	if d == nil {
		r, _, _ := procDefWindowProcW.Call(hwnd, m, wp, lp)
		return r
	}
	switch m {
	case wmClose:
		d.closeNotice()
		return 0
	case wmPaint:
		d.paintNotice(hwnd)
		return 0
	case wmEraseBkgnd:
		return 1
	case wmSetCursor:
		if cursorIn(hwnd, d.noticeButton) {
			hand, _, _ := procLoadCursorW.Call(0, idcHand)
			procSetCursor.Call(hand)
			return 1
		}
	case wmLButtonUp:
		x, y := lparamXY(lp)
		if d.noticeButton.contains(x, y) {
			d.closeNotice()
		}
		return 0
	case wmDpiChanged, wmDisplayChange:
		d.layoutNotice()
		procInvalidateRect.Call(hwnd, 0, 1)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, m, wp, lp)
	return r
}
