package gui

import (
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/profile"
)

// PageID names a page of flow.md (design revision 4.1).
type PageID string

// The pages, in order.
const (
	PageWillkommen    PageID = "willkommen"    // 1
	PageAnmelden      PageID = "anmelden"      // 2: the platform sign-in, key in memory only
	PagePruefen       PageID = "pruefen"       // 3: read-only check
	PageEinverstanden PageID = "einverstanden" // 4: the consent
	PageProgramme     PageID = "programme"     // 5: 1Password, her tools, the one admin prompt
	PageJulesLocal    PageID = "jules_local"   // 6
	PageProfil        PageID = "profil"        // 7
	PageClaude        PageID = "claude"        // 8
	PageFernwartung   PageID = "fernwartung"   // 9: only if she chose support
	PageFertig        PageID = "fertig"        // 10
)

// Pages lists every page in order.
var Pages = []PageID{
	PageWillkommen, PageAnmelden, PagePruefen, PageEinverstanden, PageProgramme,
	PageJulesLocal, PageProfil, PageClaude, PageFernwartung, PageFertig,
}

// consentIndex is the position of the consent page: no page after it can be
// reached before her consent is recorded.
var consentIndex = indexOf(PageEinverstanden)

func indexOf(p PageID) int {
	for i, q := range Pages {
		if q == p {
			return i
		}
	}
	return -1
}

// Phase is where a page's stage stands.
type Phase string

// The phases of a page's stage.
const (
	PhaseIdle    Phase = ""        // not started
	PhaseRunning Phase = "running" // the stage runs
	PhaseWaiting Phase = "waiting" // the stage waits for her (a sign-in, a click)
	PhaseDone    Phase = "done"    // finished; "Weiter" is open
	PhaseFailed  Phase = "failed"  // failed; she can try again
	PhaseStopped Phase = "stopped" // it cannot go on (a blocking policy)
)

// Support choices on the consent page.
const (
	SupportOnRequest = profile.ModeOnRequest // "auf-anfrage", recommended
	SupportStanding  = profile.ModeStanding  // "staendig", only if her profile offers it
	SupportNone      = "nicht"               // "nicht einrichten"
)

// Text is a catalog key with its placeholder values, resolved when the page is drawn.
type Text struct {
	Key  i18n.Key
	Vars map[string]string
}

// T is shorthand for a Text without placeholders.
func T(k i18n.Key) Text { return Text{Key: k} }

// CheckRow is one line of the read-only check (page 3).
type CheckRow struct {
	Label Text
	Value Text
	Tone  Tone
}

// State is what the window shows. Stage drivers change it through the
// controller's Update; the pages read it.
type State struct {
	Address i18n.Address
	Name    string // her first name; empty when unknown
	Profile *profile.Profile

	Phases  map[PageID]Phase
	Notes   map[PageID]Text // one status sentence per page, set by its stage
	Consent Consent
	Earlier *Earlier // an earlier run of hers that page 1 offers to go on with; nil: none

	SignIn SignIn
	Check  []CheckRow // the preview's rows of page 3; the program shows step 00's lines (Progress) instead
	// NoReport: «Bericht an Jules senden» is not offered, because no sender is wired (jules-api has no route for
	// the report yet). The preview offers it.
	NoReport  bool
	PlanIDs   []string // program ids from the PLAN lines, for the consent page
	Remote    []Text   // other remote access found by the check, for the consent page
	NeedAdmin bool     // the plan holds machine steps (one admin prompt)
	// VaultAlias is the old path her files name, when the plan makes it a
	// junction to her clone (contracts r4.2, the vault alias); empty otherwise.
	VaultAlias string

	Progress map[PageID]*Progress

	Programmes Programmes
	Profil     ProfilStage
	Servers    []Server
	Support    SupportStage
	Fertig     FertigInfo
	// MCPConnected: step 50 checked her key against JS-MCP (HTTP 200): Claude is connected to Jules Solutions.
	MCPConnected bool
	// Undo is «Rückgängig machen» on page 10: "" (not asked), "sucht" (the list is being made), "liste" (the list to
	// confirm), "laeuft", "fertig", "teilweise" (a step failed).
	Undo string
	// UndoAdmin: «Rückgängig machen» reverts a machine part too, with one admin prompt (the list says so).
	UndoAdmin bool
	// UndoOpen: an undo began and has not finished, in this run or in an earlier one, at UndoSince (empty: not known).
	UndoOpen  bool
	UndoSince string
	// UndoKept: her workspace stays, because work of her own is in it.
	UndoKept bool
	// UndoFailed: what an undo that is done in part has left.
	UndoFailed []UndoPart
	// UndoAgain: something stood in the way of a step that needs her programs, so those stay too, and the next undo takes the
	// rest.
	UndoAgain bool
	// SupportThere: support access is on her PC, whole or in part, whatever she chose in this run (page 5 on).
	SupportThere bool
}

// UndoPart is one part of «Rückgängig machen»: a row of its list, or a step without one. Without either it is the machine
// part as a whole.
type UndoPart struct {
	Step string // the engine's step
	Row  string // the row's id; empty: the step has none
}

// Earlier is an earlier run of hers, from the state record and her bundle on disk (contracts.md section 5).
type Earlier struct {
	Page    PageID // where «Weitermachen» goes on: the sign-in, or a page after the consent page; empty: nowhere
	Last    bool   // page 10 was reached: page 1 offers it directly
	Undo    bool   // an undo has not finished: the start goes to page 10
	Support string // her support choice, as her consent records it
	// SupportThere: support access is on her PC.
	SupportThere bool
	Profile      *profile.Profile
}

// goesOn: «Weitermachen» has a page to go on at.
func (e *Earlier) goesOn() bool {
	return e != nil && (e.Page == PageAnmelden || indexOf(e.Page) > consentIndex)
}

// goOn takes the earlier run up at page: her profile, and past the consent page the consent it holds. At the sign-in she
// starts again with the pages that follow it, and page 4 asks her again.
func (s *State) goOn(page PageID) int {
	e := s.Earlier
	s.Earlier, s.SupportThere = nil, e.SupportThere
	s.ApplyProfile(e.Profile)
	i := indexOf(page)
	if i > consentIndex {
		s.Consent.Given, s.Consent.Support = true, e.Support
	}
	return i
}

// Consent is her answer on page 4.
type Consent struct {
	Given    bool
	Support  string          // SupportOnRequest, SupportStanding or SupportNone
	Optional map[string]bool // "obsidian", "index"
}

// SignIn is page 2's sub-state.
type SignIn struct {
	Step       string // "browser", "code", "paste", "profile", "done"
	URL        string // device-code fallback: where to type the code
	Code       string
	Error      i18n.Key // one of anmelden.nicht_freigegeben, abgelaufen, gesperrt, zu_viele, schluessel_fehler
	RetryAfter string   // seconds, for anmelden.zu_viele
}

// Programmes is page 5's sub-state: 5a 1Password, 5b her tools, 5c the admin prompt.
type Programmes struct {
	Part           string // "1p", "user", "admin", "ohne_admin" (parts no elevated phase of this program does), "done"
	OnePassword    string // "installieren", "anleitung", "hello", "fertig"
	AdminCancelled bool
	AdminFailed    bool     // the admin's part did not finish; the page's note says so
	Missing        []string // program ids that wait for an admin
}

// ProfilStage is page 7's sub-state.
type ProfilStage struct {
	Step       string // "zwei_geraete", "github", "klon", "umgebung", "einrichtung", "fertig"
	OriginDate string // for a two-machine client: the date of origin's last commit
	Code       string // "github": the one-time code she types on GitHub's page
	URL        string // "github": that page
}

// Server is one MCP server in `claude mcp list` (page 8).
type Server struct {
	Name      string
	Connected bool
	Checked   bool
}

// SupportStage is page 9's sub-state.
type SupportStage struct {
	// The machine part (stages.SupportStage): "wartet" (for an earlier start's elevated run; the page's note says so),
	// "nicht_gewaehlt", "nicht_gebaut", "abgewaehlt" (an earlier run's is there, and she chose none), "von_frueher" (an
	// earlier run's is there, not set up anew), "admin" (its own prompt),
	// "eingerichtet", "fehlgeschlagen", "abgelehnt" (something on this PC stands in the way; the page's note says
	// what), "spaeter" (the prompt was cancelled), "entfernen", "entfernt".
	// Tailscale and the test with Jules: "tailscale", "falsches_netz", "teilen", "test", "ok".
	Step    string
	Tailnet string
	Since   string // the time of the test connection
	AtBoot  bool   // removed, and Windows deletes a small rest at the next start
}

// FertigInfo is what page 10 names.
type FertigInfo struct {
	Folder   string
	Shortcut string
	LogPath  string
	// Open: a part of her setup waits for an administrator or for Jules.
	Open bool
	// Help: support access is there, and with it the Start-menu entry the page names.
	Help    bool
	KeyItem string // her key's item in 1Password, which «Rückgängig machen» leaves there
	// ProgramCopy: the elevated phase's copy of this program is in %ProgramFiles%, which «Rückgängig machen» leaves there
	// too.
	ProgramCopy bool
	// CanDelete: the question whether the downloaded installer goes is asked (the installed copy is there, and the
	// running program is her download).
	CanDelete bool
}

// NewState is the state at launch: her name and form of address from the
// Mark of the Web hint, or "Sie" and no name.
func NewState(addr i18n.Address, name string) *State {
	if addr != i18n.Du {
		addr = i18n.Sie
	}
	return &State{
		Address:  addr,
		Name:     name,
		Phases:   map[PageID]Phase{},
		Notes:    map[PageID]Text{},
		Progress: map[PageID]*Progress{},
		Consent:  Consent{Support: SupportOnRequest, Optional: map[string]bool{}},
	}
}

// ApplyProfile takes her name, form of address and workspace from her profile
// (page 2 on, design revision 4.1).
func (s *State) ApplyProfile(p *profile.Profile) {
	s.Profile = p
	s.Address = p.Address
	if p.Name != "" {
		s.Name = p.Name
	}
	if !p.Support.Offer {
		s.Consent.Support = SupportNone
	}
}

// SupportChosen reports whether page 9 is part of her run.
func (s *State) SupportChosen() bool {
	return s.Consent.Support == SupportOnRequest || s.Consent.Support == SupportStanding
}

// progress returns the page's progress list, creating it.
func (s *State) progress(p PageID) *Progress {
	pr, ok := s.Progress[p]
	if !ok {
		pr = &Progress{}
		s.Progress[p] = pr
	}
	return pr
}
