package helper

import (
	"fmt"
	"strconv"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/gate"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// The catalog keys the helper shows (gate.* is t31's part of the catalog).
const (
	KeyBannerVerbunden  i18n.Key = "gate.banner.verbunden"   // {zeit}
	KeyBannerTrennen    i18n.Key = "gate.banner.trennen"     // the banner's button
	KeyNoticeTitle      i18n.Key = "gate.notiz.titel"        // the window's title
	KeyNoticeText       i18n.Key = "gate.notiz.text"         // the line above the times
	KeyNoticeLine       i18n.Key = "gate.notiz.zeile"        // {von} {bis}
	KeyNoticeLineActive i18n.Key = "gate.notiz.zeile_laeuft" // {von}: still connected
	KeyNoticeMore       i18n.Key = "gate.notiz.weitere"      // {anzahl} more not shown
	KeyClose            i18n.Key = "common.schliessen"
)

// Keys is every key the helper can show. A test checks each against the
// catalog.
var Keys = []i18n.Key{
	KeyBannerVerbunden, KeyBannerTrennen, KeyNoticeTitle, KeyNoticeText,
	KeyNoticeLine, KeyNoticeLineActive, KeyNoticeMore, KeyClose,
}

// Address is her form of address from the gate's answer. An empty or unknown
// value is Sie, as on the installer's page 1 when the download has no mark:
// the helper and her window use this one rule.
func Address(s string) i18n.Address {
	a, err := i18n.ParseAddress(s)
	if err != nil {
		return i18n.Sie
	}
	return a
}

// Text is one catalog text with its placeholders' values.
type Text struct {
	Key  i18n.Key
	Vars map[string]string
}

// BannerView is the banner: one line and the "Trennen" button.
type BannerView struct {
	Line   Text
	Action Text
}

// NoticeView is the "Jules war verbunden" window.
type NoticeView struct {
	Title Text
	Intro Text
	Lines []Text
	More  *Text // the visits beyond the page, if any
	Close Text
	// Count is the number of visits shown. When she closes the window, the
	// helper acknowledges that many (absence-ack count=<Count>), so a visit
	// that arrives while the window is open is shown again, not lost.
	Count int
}

// Screen is everything the helper shows. A nil part is hidden.
type Screen struct {
	Banner *BannerView
	Notice *NoticeView
}

// Empty reports whether the screen shows nothing.
func (s Screen) Empty() bool { return s.Banner == nil && s.Notice == nil }

// Decide turns the gate's answer into what she sees, at now in loc.
//
// The banner shows exactly when the gate reports an active visit (its
// Banner field: verbunden, with the visit's start); the window shows when
// visits are waiting for her to see them. Nothing else ever shows.
func Decide(r gate.Response, now time.Time, loc *time.Location) Screen {
	var s Screen
	if r.Banner != nil {
		s.Banner = &BannerView{
			Line:   Text{Key: KeyBannerVerbunden, Vars: map[string]string{"zeit": Clock(r.Banner.Since, now, loc)}},
			Action: Text{Key: KeyBannerTrennen},
		}
	}
	if len(r.Notices) > 0 {
		n := &NoticeView{
			Title: Text{Key: KeyNoticeTitle},
			Intro: Text{Key: KeyNoticeText},
			Close: Text{Key: KeyClose},
			Count: len(r.Notices),
		}
		for _, v := range r.Notices {
			if v.To.IsZero() {
				n.Lines = append(n.Lines, Text{Key: KeyNoticeLineActive, Vars: map[string]string{"von": Clock(v.From, now, loc)}})
				continue
			}
			n.Lines = append(n.Lines, Text{Key: KeyNoticeLine, Vars: map[string]string{
				"von": Clock(v.From, now, loc),
				"bis": Clock(v.To, now, loc),
			}})
		}
		if more := r.NoticesTotal - len(r.Notices); more > 0 {
			n.More = &Text{Key: KeyNoticeMore, Vars: map[string]string{"anzahl": strconv.Itoa(more)}}
		}
		s.Notice = n
	}
	return s
}

// Clock writes a time in digits only, so it needs no words of the catalog:
// "14:05" on the day of now, "1.12. 14:05" on another day this year, and
// "1.12.2025 14:05" in another year.
func Clock(t, now time.Time, loc *time.Location) string {
	t, now = t.In(loc), now.In(loc)
	hm := fmt.Sprintf("%02d:%02d", t.Hour(), t.Minute())
	switch {
	case t.Year() == now.Year() && t.YearDay() == now.YearDay():
		return hm
	case t.Year() == now.Year():
		return fmt.Sprintf("%d.%d. %s", t.Day(), int(t.Month()), hm)
	default:
		return fmt.Sprintf("%d.%d.%d %s", t.Day(), int(t.Month()), t.Year(), hm)
	}
}

// Rendered is a Screen with its texts filled from the catalog.
type Rendered struct {
	Banner *RenderedBanner
	Notice *RenderedNotice
}

// RenderedBanner is the banner's two texts.
type RenderedBanner struct{ Line, Action string }

// RenderedNotice is the window's texts.
type RenderedNotice struct {
	Title, Intro string
	Lines        []string
	Close        string
	Count        int
}

// Render fills a Screen's texts from the catalog in her form of address. It
// fails on a missing key or placeholder, so a wrong text never shows half.
func Render(s Screen, v i18n.View) (Rendered, error) {
	var out Rendered
	t := func(x Text) (string, error) { return v.T(x.Key, x.Vars) }
	if s.Banner != nil {
		line, err := t(s.Banner.Line)
		if err != nil {
			return Rendered{}, err
		}
		action, err := t(s.Banner.Action)
		if err != nil {
			return Rendered{}, err
		}
		out.Banner = &RenderedBanner{Line: line, Action: action}
	}
	if s.Notice != nil {
		n := &RenderedNotice{Count: s.Notice.Count}
		var err error
		if n.Title, err = t(s.Notice.Title); err != nil {
			return Rendered{}, err
		}
		if n.Intro, err = t(s.Notice.Intro); err != nil {
			return Rendered{}, err
		}
		for _, l := range s.Notice.Lines {
			line, err := t(l)
			if err != nil {
				return Rendered{}, err
			}
			n.Lines = append(n.Lines, line)
		}
		if s.Notice.More != nil {
			more, err := t(*s.Notice.More)
			if err != nil {
				return Rendered{}, err
			}
			n.Lines = append(n.Lines, more)
		}
		if n.Close, err = t(s.Notice.Close); err != nil {
			return Rendered{}, err
		}
		out.Notice = n
	}
	return out, nil
}
