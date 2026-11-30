// Package gui is the guided installer's window: the pages of flow.md, built
// from the catalog, and the navigation between them.
//
// The window has two halves. This package's portable half (no build tags)
// turns the installer's State into a ViewModel: every string in it is already
// resolved from the catalog in her form of address, so the frontend holds no
// text at all. The Windows half (app_windows.go, built with the Wails tags)
// shows the ViewModel in a WebView2 window and sends her clicks back as actions.
package gui

import "strings"

// Span is a run of text, bold or not. The catalog marks bold with **.
type Span struct {
	Text string `json:"t"`
	Bold bool   `json:"b,omitempty"`
}

// Rich splits a catalog text on ** into spans.
func Rich(s string) []Span {
	parts := strings.Split(s, "**")
	out := make([]Span, 0, len(parts))
	for i, p := range parts {
		if p == "" {
			continue
		}
		out = append(out, Span{Text: p, Bold: i%2 == 1})
	}
	return out
}

// Tone colours a row or a note.
type Tone string

// The tones a row or note can take.
const (
	ToneOK   Tone = "ok"   // a tick
	ToneNote Tone = "note" // something she should read
	ToneStop Tone = "stop" // it cannot go on
	ToneRun  Tone = "run"  // in progress
	ToneWait Tone = "wait" // not started
	ToneFail Tone = "fail" // failed
	TonePlan Tone = "plan" // will be set up
)

// Row is one line of a list: a label, a value, a tone.
type Row struct {
	Label string `json:"label"`
	Value []Span `json:"value,omitempty"`
	Tone  Tone   `json:"tone,omitempty"`
}

// Option is one choice of a radio group.
type Option struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Selected bool   `json:"selected,omitempty"`
}

// BlockKind names how a block is drawn.
type BlockKind string

// The block kinds the frontend draws.
const (
	BlockText    BlockKind = "text"    // a paragraph
	BlockLead    BlockKind = "lead"    // the page's opening paragraph, larger
	BlockNote    BlockKind = "note"    // a boxed paragraph with a tone
	BlockList    BlockKind = "list"    // rows: label, value, tone
	BlockBullets BlockKind = "bullets" // rich paragraphs as a bullet list
	BlockSteps   BlockKind = "steps"   // rich paragraphs as a numbered list
	BlockChoice  BlockKind = "choice"  // a radio group
	BlockCheck   BlockKind = "check"   // one checkbox
	BlockPicture BlockKind = "picture" // a screenshot with its caption
	BlockGroup   BlockKind = "group"   // a heading over the blocks that follow
	BlockCode    BlockKind = "code"    // a short code she types (device code)
	BlockSecret  BlockKind = "secret"  // a masked input (key paste)
)

// Block is one piece of a page.
type Block struct {
	Kind        BlockKind `json:"kind"`
	Spans       []Span    `json:"spans,omitempty"`       // text, lead, note, group heading, check label
	Tone        Tone      `json:"tone,omitempty"`        // note
	Rows        []Row     `json:"rows,omitempty"`        // list
	Items       [][]Span  `json:"items,omitempty"`       // bullets, steps
	Name        string    `json:"name,omitempty"`        // choice and check: the action value's name
	Options     []Option  `json:"options,omitempty"`     // choice
	Checked     bool      `json:"checked,omitempty"`     // check
	Image       string    `json:"image,omitempty"`       // picture: its file under bilder/
	Caption     string    `json:"caption,omitempty"`     // picture
	Missing     bool      `json:"missing,omitempty"`     // picture: the file is not there yet
	Placeholder string    `json:"placeholder,omitempty"` // picture: the text shown while it is missing
	Button      string    `json:"button,omitempty"`      // secret: its button's label
	Code        string    `json:"code,omitempty"`        // code
	Action      string    `json:"action,omitempty"`      // secret: the action its value goes to
}

// Action is a button.
type Action struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Primary  bool   `json:"primary,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
	Quiet    bool   `json:"quiet,omitempty"` // drawn as a text link
}

// Dialog is a question over the page, such as "close while it runs?".
type Dialog struct {
	Spans   []Span   `json:"spans"`
	Blocks  []Block  `json:"blocks,omitempty"`
	Actions []Action `json:"actions"`
}

// ViewModel is everything the frontend draws for one moment.
type ViewModel struct {
	Lang        string   `json:"lang"`
	WindowTitle string   `json:"windowTitle"`
	Page        PageID   `json:"page"`
	Step        int      `json:"step"`
	Steps       int      `json:"steps"`
	StepLabel   string   `json:"stepLabel"`
	Title       string   `json:"title"`
	Blocks      []Block  `json:"blocks"`
	Actions     []Action `json:"actions"`
	Busy        bool     `json:"busy,omitempty"`
	Dialog      *Dialog  `json:"dialog,omitempty"`
	Rail        []Rail   `json:"rail"`
}

// Rail is one entry of the page list at the window's side.
type Rail struct {
	Page    PageID `json:"page"`
	Label   string `json:"label"`
	State   string `json:"state"` // done, current, todo
	Numeral int    `json:"n"`
}
