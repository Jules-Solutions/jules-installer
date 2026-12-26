package gui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// Driver runs the stages behind the pages. Package task t24 implements pages
// 2 to 4, t26 pages 5 to 10; the window only shows what they report.
type Driver interface {
	// Enter runs the stage of a page when she reaches it. It reports through u
	// and returns when the stage has finished or ctx ends.
	Enter(ctx context.Context, page PageID, u *Updater) error
	// Act handles an action of a page that is not navigation (a retry, the
	// report, the key paste, "später mit Administrator", her consent).
	Act(ctx context.Context, page PageID, action, value string, u *Updater) error
}

// ErrNotYet is returned for an action that is not open yet, such as "Weiter"
// before the page's stage is done or any page after the consent before it.
var ErrNotYet = errors.New("gui: not available yet")

// Controller holds the state, the current page and the navigation rules.
type Controller struct {
	mu       sync.Mutex
	cat      *i18n.Catalog
	st       *State
	drv      Driver
	cur      int
	confirm  bool
	overview bool
	owner    map[PageID]*Updater // the run whose updater last set each page's phase
	ctx      context.Context
	cancel   context.CancelFunc
	notify   func(ViewModel)
	quit     func()
	logw     io.Writer
	resume   bool
}

// Options configures a Controller.
type Options struct {
	Notify func(ViewModel) // called after every change, outside the lock
	Quit   func()          // closes the window
	Log    io.Writer       // engine lines that are not ##JS lines, and errors
	// Resume goes on with her earlier run at once (--resume, contracts.md section 5). Without it page 1 offers it.
	Resume bool
}

// NewController starts on page 1.
func NewController(cat *i18n.Catalog, st *State, drv Driver, o Options) *Controller {
	ctx, cancel := context.WithCancel(context.Background())
	if o.Notify == nil {
		o.Notify = func(ViewModel) {}
	}
	if o.Quit == nil {
		o.Quit = func() {}
	}
	if o.Log == nil {
		o.Log = io.Discard
	}
	return &Controller{cat: cat, st: st, drv: drv, owner: map[PageID]*Updater{}, ctx: ctx, cancel: cancel,
		notify: o.Notify, quit: o.Quit, logw: o.Log, resume: o.Resume}
}

// visible lists the pages of her run: page 9 only if she chose support, or if it is there from an earlier run. Once she
// has seen the page it stays, also when she removed support there.
func (c *Controller) visible() []PageID {
	out := make([]PageID, 0, len(Pages))
	for _, p := range Pages {
		if p == PageFernwartung && c.st.Consent.Given && !c.st.SupportChosen() && !c.st.SupportThere &&
			c.st.Support.Step == "" && Pages[c.cur] != PageFernwartung {
			continue
		}
		out = append(out, p)
	}
	return out
}

// Current is the page shown now.
func (c *Controller) Current() PageID {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Pages[c.cur]
}

// View draws the current page.
func (c *Controller) View() (ViewModel, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.viewLocked()
}

func (c *Controller) viewLocked() (ViewModel, error) {
	page := Pages[c.cur]
	vis := c.visible()
	nav := pageNav{steps: len(vis), confirm: c.confirm, overview: c.overview}
	for i, p := range vis {
		state := "todo"
		switch {
		case p == page:
			state = "current"
			nav.step = i + 1
		case indexOf(p) < c.cur:
			state = "done"
		}
		nav.rail = append(nav.rail, Rail{Page: p, State: state, Numeral: i + 1})
	}
	nav.canBack = c.cur > 0 && c.cur <= consentIndex && !c.st.Consent.Given
	return Build(c.cat, c.st, page, nav)
}

// changed redraws and hands the view to the window.
func (c *Controller) changed() {
	vm, err := c.View()
	if err != nil {
		fmt.Fprintln(c.logw, err)
		return
	}
	c.notify(vm)
}

// Start enters page 1, or goes on with her earlier run (Options.Resume). After an undo that has not finished it is page
// 10, with or without Resume. Without an earlier run it is page 1: a page after the consent page is never entered before
// her consent is in the state (REQ-GI-003).
func (c *Controller) Start() {
	c.mu.Lock()
	switch e := c.st.Earlier; {
	case e != nil && e.Undo:
		c.cur = c.st.goOn(PageFertig)
	case c.resume && e.goesOn():
		c.cur = c.st.goOn(e.Page)
	case c.resume && e != nil && e.Last:
		c.cur = c.st.goOn(PageFertig)
	}
	page := Pages[c.cur]
	c.mu.Unlock()
	c.enter(page)
	c.changed()
}

// Act handles her click. Navigation is the controller's; everything else
// goes to the driver of the current page.
func (c *Controller) Act(id, value string) error {
	c.mu.Lock()
	page := Pages[c.cur]
	switch id {
	case ActLos:
		if page != PageWillkommen {
			c.mu.Unlock()
			return ErrNotYet
		}
		c.st.Earlier = nil // she starts anew: page 4 asks her again
		next := c.nextLocked()
		c.mu.Unlock()
		return c.goTo(next)
	case ActWeitermachen:
		if page != PageWillkommen || !c.st.Earlier.goesOn() {
			c.mu.Unlock()
			return ErrNotYet
		}
		next := c.st.goOn(c.st.Earlier.Page)
		c.mu.Unlock()
		return c.goTo(next)
	case ActLetzteSeite:
		if page != PageWillkommen || c.st.Earlier == nil || !c.st.Earlier.Last {
			c.mu.Unlock()
			return ErrNotYet
		}
		next := c.st.goOn(PageFertig)
		c.mu.Unlock()
		return c.goTo(next)
	case ActWeiter:
		if c.st.Phases[page] != PhaseDone {
			c.mu.Unlock()
			return ErrNotYet
		}
		next := c.nextLocked()
		c.mu.Unlock()
		return c.goTo(next)
	case ActZurueck:
		if !(c.cur > 0 && c.cur <= consentIndex && !c.st.Consent.Given) {
			c.mu.Unlock()
			return ErrNotYet
		}
		c.cur--
		c.mu.Unlock()
		c.changed()
		return nil
	case ActUebersicht:
		c.overview = true
		c.mu.Unlock()
		c.changed()
		return nil
	case ActSchliessen:
		if c.overview {
			c.overview = false
			c.mu.Unlock()
			c.changed()
			return nil
		}
		c.mu.Unlock()
		c.quit()
		return nil
	case ActSchliessenNo:
		c.confirm = false
		c.mu.Unlock()
		c.changed()
		return nil
	case ActSchliessenJa:
		c.confirm = false
		c.mu.Unlock()
		c.cancel()
		c.quit()
		return nil
	case ActWahl:
		if page != PageEinverstanden || c.st.Consent.Given {
			c.mu.Unlock()
			return ErrNotYet
		}
		if !c.supportOffered(value) {
			c.mu.Unlock()
			return fmt.Errorf("gui: support mode %q is not offered", value)
		}
		c.st.Consent.Support = value
		c.mu.Unlock()
		c.changed()
		return nil
	case ActOptional:
		name, on, ok := strings.Cut(value, "=")
		if page != PageEinverstanden || c.st.Consent.Given || !ok {
			c.mu.Unlock()
			return ErrNotYet
		}
		c.st.Consent.Optional[name] = on == "true"
		c.mu.Unlock()
		c.changed()
		return nil
	case ActEinverstanden:
		if page != PageEinverstanden || c.st.Phases[page] != PhaseDone || c.st.Consent.Given {
			c.mu.Unlock()
			return ErrNotYet
		}
		c.mu.Unlock()
		// The driver records her consent (setup-state.json, with the catalog
		// version) before anything after it may run.
		if c.drv != nil {
			if err := c.drv.Act(c.ctx, page, id, value, c.updater(page)); err != nil {
				fmt.Fprintln(c.logw, err)
				return err
			}
		}
		c.mu.Lock()
		c.st.Consent.Given = true
		next := c.nextLocked()
		c.mu.Unlock()
		return c.goTo(next)
	case ActNochmals:
		c.mu.Unlock()
		c.enter(page)
		c.changed()
		return nil
	}
	c.mu.Unlock()
	if c.drv == nil {
		return nil
	}
	go func() {
		if err := c.drv.Act(c.ctx, page, id, value, c.updater(page)); err != nil {
			fmt.Fprintln(c.logw, err)
		}
		// Page 10's last question ends the program either way.
		if id == ActLoeschenJa || id == ActLoeschenNein {
			c.quit()
			return
		}
		c.changed()
	}()
	return nil
}

func (c *Controller) supportOffered(mode string) bool {
	switch mode {
	case SupportNone, SupportOnRequest:
		return true
	case SupportStanding:
		return c.st.Profile != nil && c.st.Profile.Support.Offers(SupportStanding)
	}
	return false
}

// nextLocked is the index of the next page of her run.
func (c *Controller) nextLocked() int {
	vis := c.visible()
	for _, p := range vis {
		if i := indexOf(p); i > c.cur {
			return i
		}
	}
	return c.cur
}

// goTo moves to page index i. Nothing after the consent page is reachable
// before her consent is recorded (REQ-GI-003).
func (c *Controller) goTo(i int) error {
	c.mu.Lock()
	if i > consentIndex && !c.st.Consent.Given {
		c.mu.Unlock()
		return ErrNotYet
	}
	c.cur = i
	page := Pages[i]
	c.mu.Unlock()
	c.enter(page)
	c.changed()
	return nil
}

// enter runs a page's stage, once, unless it is retried. The stage's answer
// ends the page only while its run still owns the page's phase: once a later
// run of the page (an action of hers, «Nochmals versuchen») has set the
// phase, that run reports, and this run's answer is only logged.
func (c *Controller) enter(page PageID) {
	if c.drv == nil {
		return
	}
	u := c.updater(page)
	c.mu.Lock()
	ph := c.st.Phases[page]
	if ph == PhaseRunning || ph == PhaseDone {
		c.mu.Unlock()
		return
	}
	c.st.Phases[page] = PhaseRunning
	c.owner[page] = u
	delete(c.st.Notes, page)
	c.mu.Unlock()
	go func() {
		err := c.drv.Enter(c.ctx, page, u)
		c.mu.Lock()
		owns := c.owner[page] == u
		switch {
		case err != nil && !errors.Is(err, context.Canceled):
			fmt.Fprintf(c.logw, "%s: %v\n", page, err)
			if owns {
				c.st.Phases[page] = PhaseFailed
				if _, ok := c.st.Notes[page]; !ok {
					c.st.Notes[page] = T("common.fehler")
				}
			}
		case err == nil && owns && c.st.Phases[page] == PhaseRunning:
			c.st.Phases[page] = PhaseDone
		}
		c.mu.Unlock()
		c.changed()
	}()
}

// BeforeClose is asked when she closes the window. While a stage runs it
// asks first (the program resumes where it stopped, but she should know).
func (c *Controller) BeforeClose() (prevent bool) {
	c.mu.Lock()
	running := false
	for _, ph := range c.st.Phases {
		if ph == PhaseRunning {
			running = true
		}
	}
	if running && !c.confirm {
		c.confirm = true
		c.mu.Unlock()
		c.changed()
		return true
	}
	c.mu.Unlock()
	c.cancel()
	return false
}

func (c *Controller) updater(page PageID) *Updater { return &Updater{c: c, page: page} }

// Consented reports whether her consent on page 4 is recorded.
func (c *Controller) Consented() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.st.Consent.Given
}

// Closer is a Driver that has something to end when the program ends: page
// 2's key is revoked when she stops before her consent, and wiped in any case.
type Closer interface {
	Close(consented bool)
}

// Finish ends the run: the program calls it once the window is closed.
func (c *Controller) Finish() {
	c.cancel()
	if cl, ok := c.drv.(Closer); ok {
		cl.Close(c.Consented())
	}
}

// Updater is how a stage changes what the window shows.
type Updater struct {
	c    *Controller
	page PageID
}

// Page is the page this updater reports for.
func (u *Updater) Page() PageID { return u.page }

// Update changes the state under the controller's lock, then redraws.
func (u *Updater) Update(f func(s *State)) {
	u.c.mu.Lock()
	f(u.c.st)
	u.c.mu.Unlock()
	u.c.changed()
}

// Read hands f the state under the controller's lock, without a redraw: a
// stage reads her choices with it (page 4 records her support choice).
func (u *Updater) Read(f func(s *State)) {
	u.c.mu.Lock()
	defer u.c.mu.Unlock()
	f(u.c.st)
}

// Phase sets the page's phase, and makes this updater's run the page's
// owner: only the owner's answer ends the page (Controller.enter).
func (u *Updater) Phase(p Phase) {
	u.c.mu.Lock()
	u.c.st.Phases[u.page] = p
	u.c.owner[u.page] = u
	u.c.mu.Unlock()
	u.c.changed()
}

// Note sets the page's status sentence.
func (u *Updater) Note(k i18n.Key, vars map[string]string) {
	u.Update(func(s *State) { s.Notes[u.page] = Text{Key: k, Vars: vars} })
}

// Line takes one line of engine output: a ##JS line becomes a row of the
// page's progress list; every line also goes to the log.
func (u *Updater) Line(raw string) {
	fmt.Fprintln(u.c.logw, raw)
	ev, ok, err := ParseLine(raw)
	if err != nil {
		log.Printf("gui: %v", err)
		return
	}
	if !ok {
		return
	}
	u.Update(func(s *State) { s.progress(u.page).Apply(ev) })
}

// SceneView draws one page of a prepared state as the window would show it
// there, with the rail and the step count: for the preview and the
// screenshots of every page.
func SceneView(cat *i18n.Catalog, s *State, page PageID) (ViewModel, error) {
	i := indexOf(page)
	if i < 0 {
		return ViewModel{}, fmt.Errorf("gui: unknown page %q", page)
	}
	c := NewController(cat, s, nil, Options{})
	c.cur = i
	return c.View()
}
