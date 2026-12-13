//go:build windows

package helper

import (
	"syscall"
	"testing"
	"time"
	"unsafe"
)

var procGetWindowTextW = user32.NewProc("GetWindowTextW")

// Test-only Win32 values: the opposite of each acknowledgment condition.
const (
	swShowMinNoActive = 7
	swpNoZOrder       = 0x4
	dwmwaCloak        = 13          // DWMWA_CLOAK: the window's own process cloaks it
	hwndNoTopmost     = ^uintptr(1) // (HWND)-2
)

func windowText(h uintptr) string {
	buf := make([]uint16, 256)
	n, _, _ := procGetWindowTextW.Call(h, ptr(&buf[0]), uintptr(len(buf)))
	return syscall.UTF16ToString(buf[:n])
}

// The deny side: each way the banner can be up but not seen withdraws the
// acknowledgment, and putting it right gives it back. Checked at once: the
// display re-asserts topmost only every 2 s.
func denyCases(t *testing.T, d *winDisplay) {
	t.Helper()
	var at rect
	procGetWindowRect.Call(d.banner, ptr(&at))
	wa := workArea()
	cloak := func(on uint32) func() {
		return func() {
			if r, _, _ := procDwmSetWindowAttribute.Call(d.banner, dwmwaCloak, ptr(&on), unsafe.Sizeof(on)); r != 0 {
				t.Fatalf("DWMWA_CLOAK %d: HRESULT %#x", on, r)
			}
		}
	}
	move := func(x, y int32) func() {
		return func() {
			procSetWindowPos.Call(d.banner, 0, uintptr(x), uintptr(y), 0, 0, swpNoSize|swpNoZOrder|swpNoActivate)
		}
	}
	for _, c := range []struct {
		name        string
		break_, fix func()
	}{
		{"not topmost", func() {
			procSetWindowPos.Call(d.banner, hwndNoTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
		}, d.topmost},
		{"minimized", func() { procShowWindow.Call(d.banner, swShowMinNoActive) },
			func() { procShowWindow.Call(d.banner, swShowNoActivate) }},
		{"cloaked", cloak(1), cloak(0)},
		// Far beyond any monitor: a move onto a second screen with another
		// DPI would make the banner lay itself out on the primary one again.
		{"off the screen", move(wa.Right+10000, wa.Bottom+10000), move(at.Left, at.Top)},
	} {
		c.break_()
		if d.BannerAcknowledged() {
			var r rect
			procGetWindowRect.Call(d.banner, ptr(&r))
			t.Errorf("%s: still acknowledged (window at %+v, work area %+v)", c.name, r, wa)
		}
		c.fix()
		if !d.BannerAcknowledged() {
			t.Fatalf("%s, then put right: not acknowledged", c.name)
		}
	}
}

func sendTo(hwnd uintptr, m uint32, wp, lp uintptr) {
	var res uintptr
	procSendMessageTimeoutW.Call(hwnd, uintptr(m), wp, lp, smtoAbortIfHung, 2000, ptr(&res))
}

func waitAction(t *testing.T, actions <-chan Action) Action {
	t.Helper()
	select {
	case a := <-actions:
		return a
	case <-time.After(2 * time.Second):
		t.Fatal("no action")
		return Action{}
	}
}

// The real windows: the banner is acknowledged exactly while it is up, its
// button sends Trennen, and closing the window acknowledges the visits it
// showed. The test shows the banner on this desktop for a moment.
func TestWinDisplay(t *testing.T) {
	actions := make(chan Action, 8)
	d, err := newWinDisplay(actions)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := newWinDisplay(actions); err == nil {
		t.Fatal("a second display started beside the first")
	}
	if d.BannerAcknowledged() {
		t.Fatal("acknowledged before anything was shown")
	}

	d.Show(Rendered{Banner: &RenderedBanner{Line: "Jules ist verbunden seit 14:05", Action: "Trennen"}})
	if !d.BannerAcknowledged() {
		t.Fatal("the banner is up but not acknowledged")
	}
	b := d.bannerButton
	if b.Right <= b.Left || b.Bottom <= b.Top {
		t.Fatalf("no button: %+v", b)
	}
	cx, cy := (b.Left+b.Right)/2, (b.Top+b.Bottom)/2
	sendTo(d.banner, wmLButtonUp, 0, uintptr(uint32(cy)<<16|uint32(cx)&0xffff))
	if a := waitAction(t, actions); a.Kind != ActTrennen {
		t.Fatalf("button click sent %+v, want Trennen", a)
	}
	sendTo(d.banner, wmLButtonUp, 0, 0) // beside the button: nothing
	sendTo(d.banner, wmClose, 0, 0)     // Alt+F4: the banner stays
	if !d.BannerAcknowledged() {
		t.Fatal("the banner closed without Trennen")
	}
	select {
	case a := <-actions:
		t.Fatalf("a click beside the button sent %+v", a)
	default:
	}
	if got := windowText(d.banner); got != "Jules ist verbunden seit 14:05" {
		t.Errorf("the banner's title is %q, want its line from the catalog", got)
	}
	denyCases(t, d)

	d.Show(Rendered{})
	if d.BannerAcknowledged() {
		t.Fatal("acknowledged after the banner was hidden")
	}

	d.Show(Rendered{Notice: &RenderedNotice{Title: "Jules war verbunden", Intro: "Während du weg warst:", Lines: []string{"30.11. 21:00 bis 30.11. 21:40"}, Close: "Schliessen", Count: 2}})
	n := d.notice
	if v, _, _ := procIsWindowVisible.Call(n); n == 0 || v == 0 {
		t.Fatal("the notice is not shown")
	}
	sendTo(n, wmClose, 0, 0)
	if a := waitAction(t, actions); a.Kind != ActNoticeClosed || a.Count != 2 {
		t.Fatalf("closing the notice sent %+v, want NoticeClosed with count 2", a)
	}

	// A poll that raced her click brings the same notice: it stays closed.
	// A different one (a new visit) shows.
	same := Rendered{Notice: &RenderedNotice{Title: "Jules war verbunden", Intro: "Während du weg warst:", Lines: []string{"30.11. 21:00 bis 30.11. 21:40"}, Close: "Schliessen", Count: 2}}
	d.Show(same)
	if d.notice != 0 {
		t.Fatal("the notice she just closed came back")
	}
	other := same
	other.Notice = &RenderedNotice{Title: "Jules war verbunden", Intro: "Während du weg warst:", Lines: []string{"30.11. 21:00 bis 30.11. 21:40", "seit 14:05, noch verbunden"}, Close: "Schliessen", Count: 3}
	d.Show(other)
	if v, _, _ := procIsWindowVisible.Call(d.notice); d.notice == 0 || v == 0 {
		t.Fatal("a new visit's notice did not show")
	}
}
