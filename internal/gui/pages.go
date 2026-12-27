package gui

import (
	"fmt"
	"log"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/profile"
)

// tr resolves catalog keys for one page and keeps the first error, so the
// page builders stay readable. A page with an error is not shown: Build
// returns the error instead (no English fallback exists).
type tr struct {
	v     i18n.View
	err   error
	noted bool // the page has drawn its note where it belongs (pageNote)
}

func (t *tr) s(k i18n.Key, vars map[string]string) string {
	out, err := t.v.T(k, vars)
	if err != nil && t.err == nil {
		t.err = err
	}
	return out
}

func (t *tr) k(k i18n.Key) string { return t.s(k, nil) }

func (t *tr) text(x Text) string { return t.s(x.Key, x.Vars) }

func (t *tr) para(kind BlockKind, k i18n.Key, vars map[string]string) Block {
	return Block{Kind: kind, Spans: Rich(t.s(k, vars))}
}

func (t *tr) note(tone Tone, k i18n.Key, vars map[string]string) Block {
	return Block{Kind: BlockNote, Tone: tone, Spans: Rich(t.s(k, vars))}
}

func (t *tr) group(k i18n.Key) Block {
	return Block{Kind: BlockGroup, Spans: []Span{{Text: t.k(k)}}}
}

// PictureDir is where the pictures live inside the embedded frontend.
const PictureDir = "bilder"

// pictureExists reports whether a picture file is in the frontend; assets.go
// sets it from the embedded files, tests may replace it.
var pictureExists = func(name string) bool { return false }

func (t *tr) picture(key string) Block {
	file := path.Join(PictureDir, key+".png")
	b := Block{Kind: BlockPicture, Image: file, Caption: t.k(i18n.Key("bild." + key))}
	if !pictureExists(file) {
		b.Missing = true
		b.Image = ""
		b.Placeholder = t.k("bild.fehlt")
	}
	return b
}

func (t *tr) action(id string, k i18n.Key, primary bool) Action {
	return Action{ID: id, Label: t.k(k), Primary: primary}
}

// Action ids the frontend sends back.
const (
	ActWeiter           = "weiter"
	ActZurueck          = "zurueck"
	ActLos              = "los"
	ActWeitermachen     = "weitermachen" // page 1: go on with her earlier run
	ActLetzteSeite      = "letzte_seite" // page 1: straight to page 10, which an earlier run reached
	ActEinverstanden    = "einverstanden"
	ActAbbrechen        = "abbrechen"
	ActWahl             = "wahl"     // value: the support mode
	ActOptional         = "optional" // value: "<name>=true|false"
	ActBericht          = "bericht"
	ActNochmals         = "nochmals"
	ActBrowser          = "browser"
	ActEinfuegen        = "einfuegen"  // page 2: the key paste instead of the browser
	ActSchluessel       = "schluessel" // value: the pasted key
	ActSpaeter          = "spaeter"
	ActZweiGeraeteOK    = "zwei_geraete_ok"
	ActEntfernen        = "entfernen"
	ActLoeschenJa       = "loeschen_ja"
	ActLoeschenNein     = "loeschen_nein"
	ActSchliessen       = "schliessen"
	ActSchliessenJa     = "schliessen_ja"
	ActSchliessenNo     = "schliessen_nein"
	ActRueckgaengig     = "rueckgaengig"
	ActRueckgaengigJa   = "rueckgaengig_ja"   // page 10: revert what the list names
	ActRueckgaengigNein = "rueckgaengig_nein" // page 10: keep everything
	ActUebersicht       = "uebersicht"        // "Was wird installiert?"
)

// pageNav tells Build where the page sits in her run.
type pageNav struct {
	step, steps int
	rail        []Rail
	canBack     bool
	confirm     bool // ask before closing while a stage runs
	overview    bool // "Was wird installiert?" is open
}

// Build draws one page of the state in her form of address.
func Build(c *i18n.Catalog, s *State, page PageID, nav pageNav) (ViewModel, error) {
	t := &tr{v: c.For(s.Address)}
	vm := ViewModel{
		Lang:        "de-CH",
		WindowTitle: t.k("fenster.titel"),
		Page:        page,
		Step:        nav.step,
		Steps:       nav.steps,
		StepLabel:   t.s("common.schritt", map[string]string{"n": strconv.Itoa(nav.step), "gesamt": strconv.Itoa(nav.steps)}),
		Rail:        nav.rail,
	}
	for i := range vm.Rail {
		vm.Rail[i].Label = t.k(i18n.Key(string(vm.Rail[i].Page) + ".titel"))
	}
	ph := s.Phases[page]
	vm.Busy = ph == PhaseRunning
	switch page {
	case PageWillkommen:
		buildWillkommen(t, s, &vm)
	case PageAnmelden:
		buildAnmelden(t, s, &vm)
	case PagePruefen:
		buildPruefen(t, s, &vm)
	case PageEinverstanden:
		buildEinverstanden(t, s, &vm)
	case PageProgramme:
		buildProgramme(t, s, &vm)
	case PageJulesLocal:
		buildJulesLocal(t, s, &vm)
	case PageProfil:
		buildProfil(t, s, &vm)
	case PageClaude:
		buildClaude(t, s, &vm)
	case PageFernwartung:
		buildFernwartung(t, s, &vm)
	case PageFertig:
		buildFertig(t, s, &vm)
	default:
		return ViewModel{}, fmt.Errorf("gui: unknown page %q", page)
	}
	if !t.noted {
		pageNote(t, s, page, &vm)
	}
	// Navigation: back only before her consent; "Weiter" once the stage is done.
	if page != PageWillkommen && page != PageEinverstanden && page != PageFertig {
		if nav.canBack {
			vm.Actions = append([]Action{t.action(ActZurueck, "common.zurueck", false)}, vm.Actions...)
		}
		if ph == PhaseFailed {
			vm.Actions = append(vm.Actions, t.action(ActNochmals, "common.nochmals", false))
		}
		if !hasPrimary(vm.Actions) {
			a := t.action(ActWeiter, "common.weiter", true)
			a.Disabled = ph != PhaseDone
			vm.Actions = append(vm.Actions, a)
		}
	}
	if nav.overview {
		vm.Dialog = overview(t)
	}
	if nav.confirm {
		vm.Dialog = &Dialog{
			Spans: Rich(t.k("common.schliessen_frage")),
			Actions: []Action{
				t.action(ActSchliessenNo, "common.schliessen_nein", true),
				t.action(ActSchliessenJa, "common.schliessen_ja", false),
			},
		}
	}
	if t.err != nil {
		return ViewModel{}, fmt.Errorf("gui: page %s: %w", page, t.err)
	}
	return vm, nil
}

// overviewIDs are the programs a usual run installs: the read-only list behind
// "Was wird installiert?" on page 1, before her profile and the check are known.
var overviewIDs = []string{"1password", "op", "git", "gh", "uv", "claude", "pwsh", "terminal",
	"node", "oh-my-posh", "fastfetch", "glow", "tailscale", "jules-local"}

func overview(t *tr) *Dialog {
	items := make([][]Span, 0, len(overviewIDs))
	for _, id := range overviewIDs {
		items = append(items, []Span{{Text: t.k(i18n.Key("programme." + id + ".name"))}})
	}
	return &Dialog{
		Spans:   []Span{{Text: t.k("willkommen.was_wird_installiert")}},
		Blocks:  []Block{{Kind: BlockBullets, Items: items}, t.para(BlockText, "einverstanden.schluss", nil)},
		Actions: []Action{t.action(ActSchliessen, "common.schliessen", true)},
	}
}

func hasPrimary(as []Action) bool {
	for _, a := range as {
		if a.Primary {
			return true
		}
	}
	return false
}

func buildWillkommen(t *tr, s *State, vm *ViewModel) {
	vm.Title = t.k("willkommen.titel")
	if s.Earlier != nil {
		anew := t.action(ActLos, "willkommen.neu_beginnen", false)
		on := t.action(ActWeitermachen, "willkommen.weitermachen", !s.Earlier.Last)
		last := t.action(ActLetzteSeite, "willkommen.letzte_seite", true)
		text := i18n.Key("willkommen.unfertig")
		switch goesOn := s.Earlier.goesOn(); {
		case s.Earlier.Last && goesOn:
			text, vm.Actions = "willkommen.eingerichtet_offen", append(vm.Actions, anew, on, last)
		case s.Earlier.Last:
			text, vm.Actions = "willkommen.eingerichtet", append(vm.Actions, anew, last)
		case s.Earlier.Page == PageAnmelden: // to begin anew would be the same
			text, vm.Actions = "willkommen.unfertig_anmelden", append(vm.Actions, on)
		default:
			vm.Actions = append(vm.Actions, anew, on)
		}
		vm.Blocks = append(vm.Blocks, t.para(BlockLead, text, nil))
		return
	}
	if s.Name != "" {
		vm.Blocks = append(vm.Blocks, t.para(BlockLead, "willkommen.text", map[string]string{"name": s.Name}))
	} else {
		vm.Blocks = append(vm.Blocks, t.para(BlockLead, "willkommen.text_ohne_name", nil))
	}
	vm.Actions = append(vm.Actions,
		Action{ID: ActUebersicht, Label: t.k("willkommen.was_wird_installiert"), Quiet: true},
		t.action(ActLos, "willkommen.los", true))
}

func buildAnmelden(t *tr, s *State, vm *ViewModel) {
	vm.Title = t.k("anmelden.titel")
	vm.Blocks = append(vm.Blocks,
		t.para(BlockLead, "anmelden.konto_anleitung", nil),
		t.para(BlockText, "anmelden.konto_neu", nil))
	switch s.SignIn.Step {
	case "code":
		vm.Blocks = append(vm.Blocks, t.para(BlockText, "anmelden.code_anleitung", map[string]string{"url": s.SignIn.URL, "code": s.SignIn.Code}),
			Block{Kind: BlockCode, Code: s.SignIn.Code})
	case "paste": // the last fallback (contracts section 4): masked, her clipboard cleared after reading
		vm.Blocks = append(vm.Blocks, t.para(BlockText, "anmelden.schluessel_einfuegen", nil),
			Block{Kind: BlockSecret, Action: ActSchluessel, Button: t.k("common.weiter")},
			// the clipboard history keeps what she copied; only she can delete it there
			t.para(BlockText, "anmelden.zwischenablage_verlauf", nil))
		vm.Actions = append(vm.Actions, Action{ID: ActNochmals, Label: t.k("anmelden.erneut_oeffnen"), Quiet: true}) // a fresh sign-in
	case "profile":
		vm.Blocks = append(vm.Blocks, t.note(ToneRun, "anmelden.profil_laden", nil))
	case "profil_warten": // his MVZSA2: Jules approves her and links her profile while she waits
		vm.Blocks = append(vm.Blocks, t.note(ToneWait, "anmelden.profil_warten", nil))
	case "done":
		vm.Blocks = append(vm.Blocks, t.note(ToneOK, "anmelden.fertig", map[string]string{"name": s.Name}))
	default:
		if s.Phases[PageAnmelden] != PhaseDone {
			if s.SignIn.Error == "" { // the browser sign-in is open and waits for her
				vm.Blocks = append(vm.Blocks, t.note(ToneRun, "anmelden.konto_warten", nil))
				// contracts section 4: the same authorize URL, so the pending
				// exchange still completes after she registered and was approved.
				vm.Actions = append(vm.Actions, Action{ID: ActBrowser, Label: t.k("anmelden.erneut_oeffnen"), Quiet: true})
			}
			vm.Actions = append(vm.Actions, Action{ID: ActEinfuegen, Label: t.k("anmelden.schluessel_statt_browser"), Quiet: true})
		}
	}
	if s.SignIn.Error != "" {
		vars := map[string]string{}
		if s.SignIn.Error == "anmelden.zu_viele" {
			vars["sekunden"] = s.SignIn.RetryAfter
		}
		tone := ToneStop
		if s.SignIn.Error == "anmelden.freigabe_warten" || s.SignIn.Error == "anmelden.zu_viele" {
			tone = ToneWait // a wait, not a failure: she tries again in a moment
		}
		vm.Blocks = append(vm.Blocks, t.note(tone, s.SignIn.Error, vars))
		if s.Phases[PageAnmelden] != PhaseDone && s.SignIn.Step != "paste" { // the paste field is the paste's retry
			vm.Actions = append(vm.Actions, t.action(ActNochmals, "common.nochmals", false))
		}
	}
}

func buildPruefen(t *tr, s *State, vm *ViewModel) {
	vm.Title = t.k("pruefen.titel")
	vm.Blocks = append(vm.Blocks, t.para(BlockLead, "pruefen.laeuft", nil))
	// The program's rows are step 00's lines, one per row id; the preview's are prepared check rows.
	var rows []Row
	if pr, ok := s.Progress[PagePruefen]; ok && pr.Len() > 0 {
		var unknown []string
		rows, unknown = pr.Rows(t.v)
		if len(unknown) > 0 {
			logUnknown(PagePruefen, unknown)
		}
	} else {
		for _, r := range s.Check {
			rows = append(rows, Row{Label: t.text(r.Label), Value: Rich(t.text(r.Value)), Tone: r.Tone})
		}
	}
	if len(rows) > 0 {
		notes := false
		for _, r := range rows {
			if r.Tone == ToneNote || r.Tone == ToneStop || r.Tone == ToneFail {
				notes = true
			}
		}
		vm.Blocks = append(vm.Blocks, Block{Kind: BlockList, Rows: rows})
		if s.Phases[PagePruefen] == PhaseDone { // a stop or an obstacle says so in the page's note
			if notes {
				vm.Blocks = append(vm.Blocks, t.note(ToneNote, "pruefen.mit_hinweisen", nil))
			} else {
				vm.Blocks = append(vm.Blocks, t.note(ToneOK, "pruefen.alles_bereit", nil))
			}
		}
	}
	if !s.NoReport && (s.Phases[PagePruefen] == PhaseDone || s.Phases[PagePruefen] == PhaseStopped) {
		vm.Actions = append(vm.Actions, Action{ID: ActBericht, Label: t.k("common.bericht_senden"), Quiet: true})
	}
}

func buildEinverstanden(t *tr, s *State, vm *ViewModel) {
	vm.Title = t.k("einverstanden.titel")
	vm.Blocks = append(vm.Blocks, t.para(BlockLead, "einverstanden.intro", nil))

	// Programme, by name, from the PLAN lines. A row id without a name in the
	// catalog (by its shorter forms too, as the progress rows find them) goes
	// to the log, never to the page as an id.
	vm.Blocks = append(vm.Blocks, t.group("einverstanden.gruppe.programme"))
	var names, unnamed []string
	for _, id := range s.PlanIDs {
		n, ok := t.v.RowLabel(id)
		switch {
		case !ok:
			unnamed = append(unnamed, id)
		case !slices.Contains(names, n): // one program can have several rows: its download, its configuration
			names = append(names, n)
		}
	}
	if len(unnamed) > 0 {
		logUnknown(PageEinverstanden, unnamed)
	}
	if len(names) > 0 {
		items := make([][]Span, 0, len(names))
		for _, n := range names {
			items = append(items, []Span{{Text: n}})
		}
		vm.Blocks = append(vm.Blocks, Block{Kind: BlockBullets, Items: items})
	}
	if s.NeedAdmin {
		vm.Blocks = append(vm.Blocks, t.para(BlockText, "einverstanden.admin_hinweis", nil))
	}

	vm.Blocks = append(vm.Blocks,
		t.group("einverstanden.gruppe.konto"), t.para(BlockText, "einverstanden.konto_text", nil),
		t.group("einverstanden.gruppe.1password"), t.para(BlockText, "einverstanden.1password_text", nil),
		t.group("einverstanden.gruppe.github"), t.para(BlockText, "einverstanden.github_text", nil),
		t.group("einverstanden.gruppe.tailscale"), t.para(BlockText, "einverstanden.tailscale_text", nil))

	// Her workspace, from her profile.
	if p := s.Profile; p != nil && p.Vault.Dir != "" {
		vm.Blocks = append(vm.Blocks, t.group("einverstanden.gruppe.arbeitsbereich"))
		folder := vaultFolder(p.Vault.Dir)
		if p.Vault.Mode == profile.VaultClone {
			size := p.Vault.SizeHint
			if size == "" {
				size = "?"
			}
			vm.Blocks = append(vm.Blocks, t.para(BlockText, "einverstanden.arbeitsbereich_klon", map[string]string{"ordner": folder, "groesse": size}))
		} else {
			vm.Blocks = append(vm.Blocks, t.para(BlockText, "einverstanden.arbeitsbereich_neu", map[string]string{"ordner": folder}))
		}
		// The vault alias (contracts r4.2): the old path her files name leads to the clone.
		if s.VaultAlias != "" {
			vm.Blocks = append(vm.Blocks, t.para(BlockText, "einverstanden.arbeitsbereich_alias",
				map[string]string{"alt": s.VaultAlias, "ordner": folder}))
		}
	}

	// Fernwartung: the full consent text and the choice, before anything is installed.
	if s.Profile == nil || s.Profile.Support.Offer {
		vm.Blocks = append(vm.Blocks, t.group("einverstanden.fernwartung.titel"))
		opts := []Option{{ID: SupportOnRequest, Label: t.k("einverstanden.fernwartung.wahl_anfrage")}}
		standing := s.Profile != nil && s.Profile.Support.Offers(SupportStanding)
		if standing {
			opts = append(opts, Option{ID: SupportStanding, Label: t.k("einverstanden.fernwartung.wahl_staendig")})
		}
		opts = append(opts, Option{ID: SupportNone, Label: t.k("einverstanden.fernwartung.wahl_nicht")})
		for i := range opts {
			opts[i].Selected = opts[i].ID == s.Consent.Support
		}
		vm.Blocks = append(vm.Blocks, Block{Kind: BlockChoice, Name: ActWahl, Options: opts})
		var keys []i18n.Key
		switch s.Consent.Support {
		case SupportStanding:
			keys = []i18n.Key{"einverstanden.fernwartung.staendig_offen", "einverstanden.fernwartung.staendig_sehen",
				"einverstanden.fernwartung.wie", "einverstanden.fernwartung.was", "einverstanden.fernwartung.ehrlich",
				"einverstanden.fernwartung.verlauf"}
		case SupportNone:
			keys = []i18n.Key{"einverstanden.fernwartung.nicht"}
		default:
			keys = []i18n.Key{"einverstanden.fernwartung.zu", "einverstanden.fernwartung.sehen",
				"einverstanden.fernwartung.wie", "einverstanden.fernwartung.was", "einverstanden.fernwartung.ehrlich",
				"einverstanden.fernwartung.verlauf"}
		}
		items := make([][]Span, 0, len(keys))
		for _, k := range keys {
			items = append(items, Rich(t.k(k)))
		}
		vm.Blocks = append(vm.Blocks, Block{Kind: BlockBullets, Items: items})
		if len(s.Remote) > 0 {
			found := make([]string, 0, len(s.Remote))
			for _, r := range s.Remote {
				found = append(found, t.text(r))
			}
			vm.Blocks = append(vm.Blocks, t.note(ToneNote, "einverstanden.fernwartung.anderer_zugang",
				map[string]string{"programme": strings.Join(found, ", ")}))
		}
	}

	// Optional parts.
	var opt []Block
	if s.Profile != nil {
		for _, e := range s.Profile.Extras {
			if e == "obsidian" {
				opt = append(opt, Block{Kind: BlockCheck, Name: "obsidian", Checked: s.Consent.Optional["obsidian"],
					Spans: []Span{{Text: t.k("einverstanden.optional.obsidian")}}})
			}
			if e == "index" {
				opt = append(opt, Block{Kind: BlockCheck, Name: "index", Checked: s.Consent.Optional["index"],
					Spans: []Span{{Text: t.k("einverstanden.optional.index")}}})
			}
		}
	}
	if len(opt) > 0 {
		vm.Blocks = append(vm.Blocks, t.group("einverstanden.gruppe.optional"))
		vm.Blocks = append(vm.Blocks, opt...)
	}

	// What leaves this computer.
	vm.Blocks = append(vm.Blocks, t.group("einverstanden.gruppe.verlaesst"))
	leaves := []i18n.Key{"einverstanden.verlaesst.schluessel", "einverstanden.verlaesst.claude",
		"einverstanden.verlaesst.updates", "einverstanden.verlaesst.tailscale",
		"einverstanden.verlaesst.arbeitsbereich"}
	if s.Profile != nil && contains(s.Profile.Extras, "index") {
		leaves = append(leaves, "einverstanden.verlaesst.index")
	}
	if !s.NoReport { // the report leaves only by its button, which is not offered without a sender
		leaves = append(leaves, "einverstanden.verlaesst.bericht")
	}
	items := make([][]Span, 0, len(leaves))
	for _, k := range leaves {
		items = append(items, Rich(t.k(k)))
	}
	vm.Blocks = append(vm.Blocks, Block{Kind: BlockBullets, Items: items})

	vm.Blocks = append(vm.Blocks, t.para(BlockText, "einverstanden.schluss", nil))
	ready := s.Phases[PageEinverstanden] == PhaseDone
	ja := t.action(ActEinverstanden, "einverstanden.ja", true)
	ja.Disabled = !ready
	vm.Actions = append(vm.Actions, t.action(ActAbbrechen, "einverstanden.nein", false))
	if s.Phases[PageEinverstanden] == PhaseFailed { // the -WhatIf pass failed: its note asks for another try
		vm.Actions = append(vm.Actions, t.action(ActNochmals, "common.nochmals", false))
	}
	vm.Actions = append(vm.Actions, ja)
	if s.Phases[PageEinverstanden] == PhaseStopped {
		vm.Blocks = append(vm.Blocks, t.note(ToneOK, "einverstanden.abgebrochen", nil))
		vm.Actions = []Action{t.action(ActSchliessen, "common.schliessen", true)}
	}
}

func buildProgramme(t *tr, s *State, vm *ViewModel) {
	vm.Title = t.k("programme.titel")
	// The admin's part waits: she said no at the prompt, or it did not finish. What the page said of the prompt is over.
	waits := s.Programmes.AdminCancelled || s.Programmes.AdminFailed
	part := s.Programmes.Part
	if waits {
		part = "wartet"
	}
	switch part {
	case "wartet":
		names := rowNames(t, s.Programmes.Missing)
		if len(names) == 0 {
			names = []string{t.k("programme.admin_teile")}
		}
		key := i18n.Key("programme.ohne_admin")
		if s.Programmes.AdminFailed {
			pageNote(t, s, PageProgramme, vm)
			key = "programme.admin_fehlt"
		}
		vm.Blocks = append(vm.Blocks, t.note(ToneNote, key, map[string]string{"liste": strings.Join(names, ", ")}))
	case "1p", "":
		switch s.Programmes.OnePassword {
		case "installieren":
			vm.Blocks = append(vm.Blocks, t.note(ToneRun, "programme.1p_installieren", nil))
		case "hello":
			vm.Blocks = append(vm.Blocks, t.para(BlockLead, "programme.1p_hello", nil))
		case "fertig":
			vm.Blocks = append(vm.Blocks, t.note(ToneOK, "programme.1p_fertig", nil))
		default:
			vm.Blocks = append(vm.Blocks, t.para(BlockLead, "programme.1p_anleitung", nil),
				t.picture("1password-cli-verbinden"),
				t.note(ToneRun, "programme.1p_warten", nil))
		}
	case "user":
		vm.Blocks = append(vm.Blocks, t.para(BlockLead, "programme.teil_konto", nil))
	case "admin":
		vm.Blocks = append(vm.Blocks, t.para(BlockLead, "programme.uac", nil), t.picture("uac-ja"),
			t.para(BlockText, "programme.uac_taskleiste", nil), t.picture("uac-taskleiste"))
	case "ohne_admin":
		// The machine part is not built in this version: the page names what waits for it.
		names := rowNames(t, s.Programmes.Missing)
		if len(names) == 0 {
			names = []string{t.k("programme.admin_teile")}
		}
		vm.Blocks = append(vm.Blocks, t.note(ToneNote, "programme.admin_nicht_gebaut",
			map[string]string{"liste": strings.Join(names, ", ")}))
	case "done":
		vm.Blocks = append(vm.Blocks, t.note(ToneOK, "programme.fertig", nil))
	}
	appendProgress(t, s, PageProgramme, vm)
	if waits && s.Phases[PageProgramme] != PhaseDone { // once she has gone on, only «Weiter» is left
		vm.Actions = append(vm.Actions, t.action(ActSpaeter, "programme.spaeter", false))
	}
}

func buildJulesLocal(t *tr, s *State, vm *ViewModel) {
	vm.Title = t.k("jules_local.titel")
	vm.Blocks = append(vm.Blocks, t.para(BlockLead, "jules_local.text", nil))
	appendProgress(t, s, PageJulesLocal, vm)
	// Claude is connected once step 50 has checked her key against JS-MCP; it runs on page 7, after her vault is
	// there, so the line shows where that check passed.
	if s.Phases[PageJulesLocal] == PhaseDone && s.MCPConnected {
		vm.Blocks = append(vm.Blocks, t.note(ToneOK, "jules_local.verbunden", nil))
	}
}

// pageNote draws the page's note, the one sentence its stage has set, if it has: at the end of the page, or, called by the
// page itself, before what follows from it.
func pageNote(t *tr, s *State, page PageID, vm *ViewModel) {
	t.noted = true
	note, ok := s.Notes[page]
	if !ok {
		return
	}
	tone := ToneNote
	if ph := s.Phases[page]; ph == PhaseFailed || ph == PhaseStopped {
		tone = ToneStop
	}
	vm.Blocks = append(vm.Blocks, Block{Kind: BlockNote, Tone: tone, Spans: Rich(t.text(note))})
}

// leftNames names what an undo has left, as its list did, each name once.
func leftNames(t *tr, parts []UndoPart) []string {
	var names []string
	for _, p := range parts {
		n, ok := "", false
		if p.Row != "" {
			n, ok = t.v.RowLabel(p.Row)
		}
		switch {
		case ok:
		case p.Step != "":
			n = t.s("rueckgaengig.schritt", map[string]string{"nummer": p.Step})
		default:
			n = t.k("programme.admin_teile")
		}
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	return names
}

// rowNames are the catalog's names of engine row ids; an id without one goes to the log, never to the page.
func rowNames(t *tr, ids []string) []string {
	var names, unnamed []string
	for _, id := range ids {
		if n, ok := t.v.RowLabel(id); ok {
			names = append(names, n)
		} else {
			unnamed = append(unnamed, id)
		}
	}
	if len(unnamed) > 0 {
		logUnknown(PageProgramme, unnamed)
	}
	return names
}

func buildProfil(t *tr, s *State, vm *ViewModel) {
	vm.Title = t.k("profil.titel")
	folder, size := "", ""
	if p := s.Profile; p != nil {
		folder, size = vaultFolder(p.Vault.Dir), p.Vault.SizeHint
	}
	if size == "" {
		size = "?"
	}
	switch s.Profil.Step {
	case "zwei_geraete":
		vm.Blocks = append(vm.Blocks, t.para(BlockLead, "profil.zwei_geraete", map[string]string{"datum": s.Profil.OriginDate}))
		vm.Actions = append(vm.Actions, t.action(ActZweiGeraeteOK, "profil.zwei_geraete_ok", true))
	case "github":
		vm.Blocks = append(vm.Blocks, t.para(BlockLead, "profil.github", nil), t.picture("github-anmelden"))
		if s.Profil.Code != "" {
			vm.Blocks = append(vm.Blocks, t.para(BlockText, "profil.github_code",
				map[string]string{"code": s.Profil.Code, "url": s.Profil.URL}))
		}
	case "klon":
		vm.Blocks = append(vm.Blocks, t.para(BlockLead, "profil.klon", map[string]string{"ordner": folder, "groesse": size}))
	case "umgebung":
		vm.Blocks = append(vm.Blocks, t.para(BlockLead, "profil.umgebung", nil))
	case "einrichtung":
		vm.Blocks = append(vm.Blocks, t.para(BlockLead, "profil.einrichtung", nil))
	case "fertig":
		vm.Blocks = append(vm.Blocks, t.note(ToneOK, "profil.fertig", nil))
		if s.MCPConnected {
			vm.Blocks = append(vm.Blocks, t.note(ToneOK, "jules_local.verbunden", nil))
		}
	}
	appendProgress(t, s, PageProfil, vm)
}

func buildClaude(t *tr, s *State, vm *ViewModel) {
	vm.Title = t.k("claude.titel")
	vm.Blocks = append(vm.Blocks, t.para(BlockLead, "claude.anmelden", nil), t.para(BlockText, "claude.1password", nil), t.picture("claude-login"))
	if len(s.Servers) > 0 {
		var rows []Row
		for _, sv := range s.Servers {
			switch {
			case !sv.Checked:
				rows = append(rows, Row{Label: sv.Name, Value: Rich(t.k("claude.pruefung")), Tone: ToneRun})
			case sv.Connected:
				rows = append(rows, Row{Label: t.s("claude.verbunden", map[string]string{"server": sv.Name}), Tone: ToneOK})
			case s.Phases[PageClaude] != PhaseFailed: // the program goes on looking: no reason to call Jules yet
				rows = append(rows, Row{Label: t.s("claude.noch_nicht", map[string]string{"server": sv.Name}), Tone: ToneRun})
			default:
				rows = append(rows, Row{Label: t.s("claude.nicht_verbunden", map[string]string{"server": sv.Name}), Tone: ToneFail})
			}
		}
		vm.Blocks = append(vm.Blocks, Block{Kind: BlockList, Rows: rows})
	}
}

func buildFernwartung(t *tr, s *State, vm *ViewModel) {
	vm.Title = t.k("fernwartung.titel")
	removable := true // «Fernwartung entfernen» is offered while something is set up
	switch s.Support.Step {
	case "", "wartet":
		// The page has not looked at her PC yet. While it waits for an earlier elevated run, its note says so; it promises
		// nothing, and there is nothing to click.
		removable = false
	case "nicht_gebaut":
		// This build cannot set it up: the page says so, and there is nothing set up to remove.
		vm.Blocks = append(vm.Blocks, t.note(ToneNote, "fernwartung.nicht_gebaut", nil))
		removable = false
	case "nicht_gewaehlt":
		vm.Blocks = append(vm.Blocks, t.note(ToneNote, "fernwartung.nicht_gewaehlt", nil))
		removable = false
	case "admin":
		vm.Blocks = append(vm.Blocks, t.para(BlockLead, "fernwartung.admin", nil), t.picture("uac-ja"),
			t.para(BlockText, "programme.uac_taskleiste", nil), t.picture("uac-taskleiste"))
		removable = false
	case "spaeter":
		vm.Blocks = append(vm.Blocks, t.note(ToneNote, "fernwartung.spaeter", nil))
		removable = false
	case "entfernen":
		vm.Blocks = append(vm.Blocks, t.para(BlockLead, "fernwartung.admin", nil), t.picture("uac-ja"))
		removable = false
	case "entfernt":
		vm.Blocks = append(vm.Blocks, t.note(ToneOK, "fernwartung.entfernt", nil))
		if s.Support.AtBoot {
			vm.Blocks = append(vm.Blocks, t.para(BlockText, "gate.fenster.entfernt_neustart", nil)) // as her Start-menu window says it
		}
		removable = false
	case "eingerichtet":
		vm.Blocks = append(vm.Blocks, t.note(ToneOK, "fernwartung.eingerichtet", nil))
	case "abgewaehlt":
		vm.Blocks = append(vm.Blocks, t.note(ToneNote, "fernwartung.abgewaehlt", nil))
	case "von_frueher":
		vm.Blocks = append(vm.Blocks, t.note(ToneNote, "fernwartung.von_frueher", nil))
	case "fehlgeschlagen":
		// One failed part never holds her up: page 10 is the way to the rest.
		pageNote(t, s, PageFernwartung, vm)
		if s.Phases[PageFernwartung] == PhaseFailed {
			vm.Actions = append(vm.Actions, t.action(ActSpaeter, "fernwartung.spaeter_knopf", false))
		}
		removable = s.SupportThere
	case "abgelehnt":
		// The page's note says what stands in the way (Notes); nothing was set up.
		removable = false
	case "falsches_netz":
		vm.Blocks = append(vm.Blocks, t.note(ToneStop, "fernwartung.falsches_netz", nil))
	case "teilen":
		vm.Blocks = append(vm.Blocks,
			t.note(ToneOK, "fernwartung.richtiges_netz", map[string]string{"tailnet": s.Support.Tailnet}),
			t.para(BlockText, "fernwartung.teilen", nil), t.picture("tailscale-teilen"),
			t.para(BlockText, "fernwartung.ablauf_aus", nil), t.picture("tailscale-ablauf-aus"),
			t.para(BlockText, "fernwartung.jules_annehmen", nil))
	case "test", "ok":
		since := s.Support.Since
		if since == "" {
			since = "…"
		}
		vm.Blocks = append(vm.Blocks, t.para(BlockLead, "fernwartung.test_intro", nil),
			Block{Kind: BlockSteps, Items: [][]Span{
				Rich(t.k("fernwartung.test_1")),
				Rich(t.s("fernwartung.test_2", map[string]string{"zeit": since})),
				Rich(t.k("fernwartung.test_3")),
			}},
			t.picture("startmenue-fernwartung"))
		if s.Support.Step == "ok" {
			vm.Blocks = append(vm.Blocks, t.note(ToneOK, "fernwartung.test_ok", nil))
		}
	default:
		vm.Blocks = append(vm.Blocks, t.para(BlockLead, "fernwartung.tailscale_anmelden", nil))
	}
	if removable {
		vm.Blocks = append(vm.Blocks, t.para(BlockText, "fernwartung.entfernen_hinweis", nil))
		vm.Actions = append(vm.Actions, Action{ID: ActEntfernen, Label: t.k("fernwartung.entfernen"), Quiet: true})
	}
}

func buildFertig(t *tr, s *State, vm *ViewModel) {
	vm.Title = t.k("fertig.titel")
	// undone: «Rückgängig machen» runs or has run, now or in an earlier run that did not finish. What the setup left is
	// then no longer what the page may promise.
	undone := s.Undo == "laeuft" || s.Undo == "fertig" || s.Undo == "teilweise" || s.UndoOpen
	switch {
	case s.Undo == "fertig":
		vm.Blocks = append(vm.Blocks, t.para(BlockLead, "rueckgaengig.fertig", nil))
	case s.Undo == "laeuft" || s.Undo == "teilweise": // the rows say what is reverted, and a note below what was not
	case undone && s.UndoSince == "":
		vm.Blocks = append(vm.Blocks, t.para(BlockLead, "rueckgaengig.offen_ohne_zeit", nil))
	case undone:
		vm.Blocks = append(vm.Blocks, t.para(BlockLead, "rueckgaengig.offen", map[string]string{"zeit": s.UndoSince}))
	case s.Fertig.Open:
		vm.Blocks = append(vm.Blocks, t.para(BlockLead, "fertig.text_offen", nil))
	default:
		vm.Blocks = append(vm.Blocks, t.para(BlockLead, "fertig.text", nil))
	}
	if s.Fertig.Folder != "" && !undone { // an undo may have moved it aside; one that stays is named below
		vm.Blocks = append(vm.Blocks, t.para(BlockText, "fertig.wo", map[string]string{"ordner": s.Fertig.Folder}))
	}
	if s.Fertig.Shortcut != "" && !undone {
		vm.Blocks = append(vm.Blocks, t.para(BlockText, "fertig.starten", map[string]string{"verknuepfung": s.Fertig.Shortcut}))
	}
	if s.Fertig.Help && !undone { // the Start-menu entry the text names is there
		vm.Blocks = append(vm.Blocks, t.para(BlockText, "fertig.hilfe", nil))
	} else {
		vm.Blocks = append(vm.Blocks, t.para(BlockText, "fertig.hilfe_ohne_fernwartung", nil))
	}
	if !undone {
		vm.Blocks = append(vm.Blocks, t.para(BlockText, "fertig.rueckgaengig", nil))
	}
	if s.Fertig.LogPath != "" {
		vm.Blocks = append(vm.Blocks, t.para(BlockText, "common.protokoll", map[string]string{"pfad": s.Fertig.LogPath}))
	}
	// «Rückgängig machen»: the rows of its -Uninstall pass, while it runs and after.
	switch s.Undo {
	case "sucht":
		vm.Blocks = append(vm.Blocks, t.note(ToneRun, "rueckgaengig.sucht", nil))
	case "laeuft", "fertig", "teilweise":
		appendProgress(t, s, PageFertig, vm)
	}
	var stays []Block
	if s.UndoKept {
		stays = append(stays, t.para(BlockText, "rueckgaengig.arbeit_bleibt", map[string]string{"ordner": s.Fertig.Folder}))
	}
	if s.Undo == "teilweise" {
		note := i18n.Key("rueckgaengig.teilweise")
		if s.UndoAgain {
			note = "rueckgaengig.nochmals"
		}
		vm.Blocks = append(vm.Blocks, t.note(ToneNote, note, map[string]string{"liste": strings.Join(leftNames(t, s.UndoFailed), ", ")}))
		vm.Blocks = append(vm.Blocks, stays...)
	}
	stays = append(stays, t.para(BlockText, "rueckgaengig.bleibt", map[string]string{"eintrag": s.Fertig.KeyItem}))
	if s.Fertig.ProgramCopy {
		stays = append(stays, t.para(BlockText, "rueckgaengig.bleibt_programm", nil))
	}
	if s.Undo == "fertig" {
		vm.Blocks = append(vm.Blocks, stays...)
	}
	// To finish an undo that did not is what she came back for: its button is the page's first.
	finish := s.UndoOpen && (s.Undo == "" || s.Undo == "sucht" || s.Undo == "teilweise" && s.UndoAgain)
	if s.Undo != "fertig" {
		vm.Actions = append(vm.Actions, Action{ID: ActRueckgaengig, Label: t.k("common.rueckgaengig"), Quiet: !finish, Primary: finish,
			Disabled: s.Undo == "laeuft" || s.Undo == "sucht"})
	}
	if !s.NoReport {
		vm.Actions = append(vm.Actions, Action{ID: ActBericht, Label: t.k("common.bericht_senden"), Quiet: true})
	}
	if s.Fertig.CanDelete && (!undone || s.Undo == "fertig") {
		vm.Blocks = append(vm.Blocks, t.group("fertig.loeschen_frage"))
		vm.Actions = append(vm.Actions,
			t.action(ActLoeschenNein, "fertig.loeschen_nein", false),
			t.action(ActLoeschenJa, "fertig.loeschen_ja", true))
	} else {
		// No installed copy yet: the download is what «Rückgängig machen» runs from later, so it stays.
		if s.Undo != "fertig" {
			vm.Blocks = append(vm.Blocks, t.para(BlockText, "fertig.installer_behalten", nil))
		}
		vm.Actions = append(vm.Actions, t.action(ActSchliessen, "common.schliessen", !finish))
	}
	if s.Undo == "liste" {
		var rows []Row
		if pr, ok := s.Progress[PageFertig]; ok {
			var unknown []string
			rows, unknown = pr.Rows(t.v)
			if len(unknown) > 0 {
				logUnknown(PageFertig, unknown)
			}
		}
		blocks := []Block{{Kind: BlockList, Rows: rows}}
		if s.UndoAdmin {
			blocks = append(blocks, t.para(BlockText, "rueckgaengig.admin", nil))
		}
		blocks = append(blocks, stays...)
		vm.Dialog = &Dialog{
			Spans:  Rich(t.k("rueckgaengig.frage")),
			Blocks: blocks,
			Actions: []Action{
				t.action(ActRueckgaengigNein, "common.abbrechen", false),
				t.action(ActRueckgaengigJa, "common.rueckgaengig", true),
			},
		}
	}
}

func appendProgress(t *tr, s *State, page PageID, vm *ViewModel) {
	pr, ok := s.Progress[page]
	if !ok || pr.Len() == 0 {
		return
	}
	rows, unknown := pr.Rows(t.v)
	if len(unknown) > 0 {
		logUnknown(page, unknown)
	}
	vm.Blocks = append(vm.Blocks, Block{Kind: BlockList, Rows: rows})
}

// logUnknown reports engine text keys the catalog cannot show. They never stop
// the page; the engine contract test catches them before a release.
var logUnknown = func(page PageID, keys []string) {
	log.Printf("gui: page %s: engine text keys not in the catalog: %s", page, strings.Join(keys, ", "))
}

// vaultFolder is the folder name of her workspace, for the texts.
func vaultFolder(dir string) string {
	d := strings.TrimRight(strings.ReplaceAll(dir, "\\", "/"), "/")
	if i := strings.LastIndex(d, "/"); i >= 0 {
		return d[i+1:]
	}
	return d
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
