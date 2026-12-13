package gui

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// lateDriver holds a page's stage until the test hands it its answer.
type lateDriver struct {
	entered chan struct{}
	answer  chan error
}

func (d *lateDriver) Enter(context.Context, PageID, *Updater) error {
	d.entered <- struct{}{}
	return <-d.answer
}

func (d *lateDriver) Act(context.Context, PageID, string, string, *Updater) error { return nil }

// F5 (d), the controller's half (#12 review, finding 5): a stage's answer
// ends its page only while its run still owns the page. Once a later run of
// the page (her paste, «Nochmals versuchen») has set the page's phase, a late
// nil does not mark the page done and a late error does not mark it failed.
// The permit side: the run that still owns its page is marked done by its
// nil and failed by its error.
func TestLateAnswerOfAnEndedRunLeavesThePhase(t *testing.T) {
	late := errors.New("a late answer")
	for _, tc := range []struct {
		name   string
		later  bool // a later run set the page's phase meanwhile
		answer error
		want   Phase
	}{
		{"the owner's nil", false, nil, PhaseDone},
		{"the owner's error", false, late, PhaseFailed},
		{"an ended run's nil", true, nil, PhaseRunning},
		{"an ended run's error", true, late, PhaseRunning},
	} {
		d := &lateDriver{entered: make(chan struct{}, 1), answer: make(chan error)}
		redrawn := make(chan struct{}, 8)
		var armed atomic.Bool
		c := NewController(catalog(t), richState(t, i18n.Du), d, Options{Notify: func(ViewModel) {
			if armed.Load() {
				redrawn <- struct{}{}
			}
		}})
		c.cur = indexOf(PageAnmelden)
		c.enter(PageAnmelden)
		<-d.entered
		if tc.later {
			// Her paste: a run of its own, with its own updater, sets the page running.
			c.updater(PageAnmelden).Phase(PhaseRunning)
		}
		armed.Store(true)
		d.answer <- tc.answer
		select {
		case <-redrawn: // the stage's goroutine has handled its answer
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the controller never handled the stage's answer", tc.name)
		}
		c.mu.Lock()
		got, note := c.st.Phases[PageAnmelden], c.st.Notes[PageAnmelden]
		c.mu.Unlock()
		if got != tc.want {
			t.Errorf("%s: phase %q, want %q", tc.name, got, tc.want)
		}
		if tc.later && note.Key != "" {
			t.Errorf("%s: an ended run set the note %q", tc.name, note.Key)
		}
	}
}
