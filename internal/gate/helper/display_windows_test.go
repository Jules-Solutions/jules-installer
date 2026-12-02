//go:build windows

package helper

import (
	"testing"
	"time"
)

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
}
