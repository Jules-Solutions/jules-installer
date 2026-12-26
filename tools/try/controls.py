import subprocess, re, sys
import os
W = os.getcwd().replace("\\", "/") + "/"
sys.stdout.reconfigure(encoding="utf-8")
CMD = ["./cmd/jules-setup", "-run", "TestWindowConfig|TestEarlierRun|TestNoWindow|TestDispatchSubcommandWindow"]
ST, GUI, EL, GW = ["./internal/stages"], ["./internal/gui"], ["./internal/elevate"], ["./internal/gate/window"]
SU = ["./internal/support", "-run", "TestSetup|TestRefus|TestPreflight|TestCatalog|Refused|Installed|TestRemoval"]
MA, FW, PG, FE, AS, RE = ("internal/stages/" + x for x in ("machine.go", "fernwartung.go", "programme.go", "fertig.go", "after.go", "resume.go"))
P, GC, GS, RU, LO, LW = "internal/gui/pages.go", "internal/gui/controller.go", "internal/gui/state.go", "internal/elevate/runner.go", "internal/elevate/lock.go", "internal/elevate/lock_windows.go"
DR = "internal/stages/stages.go"
AF, GG, WS, IN = "cmd/jules-setup/after.go", "cmd/jules-setup/gate.go", "internal/gate/window/session.go", "internal/support/installed.go"
M = [
 ("nothing changed", [], [ST, GUI, EL, CMD]),
 ("NEW a refusal counts as an unfinished setup", [(MA, "			return supportRefused, gui.Text{Key: i18n.Key(l.TextKey), Vars: l.Args}\n", "			return supportFailed, gui.Text{Key: i18n.Key(l.TextKey), Vars: l.Args}\n")], [ST]),
 ("NEW page 5 does not hand the reason on", [(MA, "		o.why = why\n", "		_ = why\n")], [ST]),
 ("NEW a refusal without what stands in the way", [(MA, "gui.Text{Key: i18n.Key(l.TextKey), Vars: l.Args}\n", "gui.Text{Key: i18n.Key(l.TextKey)}\n")], [ST]),
 ("NEW a refusal ends her run", [(FW, "supportRefused, why })\n	return StageWaiting, nil", "supportRefused, why })\n	return StageDone, nil")], [ST]),
 ("NEW a refusal offers the removal", [(P, "		// The page's note says what stands in the way (Notes); nothing was set up.\n		removable = false\n", "		// The page's note says what stands in the way (Notes); nothing was set up.\n")], [ST, GUI]),
 ("NEW the gate does not learn her form of address", [(MA, '	if addr != "" {\n		args[support.ArgAddress]', '	if addr != "" && false {\n		args[support.ArgAddress]')], [ST]),
 ("NEW page 9's own run leaves the address out", [(FW, 'supportEntry(mode, "", addr, s.Available)', 'supportEntry(mode, "", addr[:0], s.Available)')], [ST]),
 ("NEW a rest at the next start is not named", [(FW, "		atBoot = support.FinishesAtBoot(r)\n", "		atBoot = support.FinishesAtBoot(r) && false\n")], [ST]),
 ("NEW the page keeps that rest to itself", [(P, "		if s.Support.AtBoot {", "		if s.Support.AtBoot && false {")], [GUI]),
 ("NEW the undo does not name the program's copy", [(P, "	if s.Fertig.ProgramCopy {", "	if s.Fertig.ProgramCopy && false {")], [GUI]),
 ("NEW page 10 does not look for the copy", [(FE, "ProgramCopy: f.installed()}", "ProgramCopy: f.installed() && false}")], [ST]),
 ("E1 the undo switch goes with a value", [(RU, '					args = append(args, "-"+name) // validated "true"\n', '					args = append(args, "-"+name, e.Args[name])\n')], [EL]),
 ("S1 a result is read after a run that wrote none", [(MA, "	default:\n		return elevate.Result{}, fmt.Errorf(\"%w: exit %d\", ErrNoResult, code)\n", "	default:\n")], [ST]),
 ("S2 an earlier run's result counts", [(MA, "	if res.Started.Before(launched.Add(-resultSkew)) {", "	if res.Started.Before(launched.Add(-resultSkew)) && false {")], [ST]),
 ("S3 a row already there goes to the administrator", [(PG, "	if ev.Kind == gui.KindNote || ev.Kind == gui.KindPlan {", "	if ev.Kind != \"\" {")], [ST]),
 ("S5 a failed support setup fails page 5", [(PG, "failedSteps(plan, res, sstep)", "failedSteps(plan, res, sstep[:0])")], [ST]),
 ("S7 a mode this build does not offer goes in", [(MA, "	if !slices.Contains(support.Offered, gate.Mode(mode)) {", "	if !slices.Contains(support.Offered, gate.Mode(mode)) && false {")], [ST]),
 ("S8 no record of the check: the account is hidden", [(MA, '		log.printf("support: no record of step 00 in %s; jules-support stays visible on the sign-in screen", dir)\n		return support.PCManaged', '		log.printf("support: no record of step 00 in %s; jules-support stays visible on the sign-in screen", dir)\n		return support.PCPrivate')], [ST]),
 ("S9 the machine's undo runs after her steps", [(FE, "		if !machineDone && !stepLess(planToolchain, s.ID) {", "		if !machineDone && !stepLess(planToolchain, s.ID) && false {")], [ST]),
 ("S10 the list asks for the administrator", [(FE, "		machineDone = true\n		if whatIf {", "		machineDone = true\n		if whatIf {\n			if f.Machine != nil {\n				_, _ = f.Machine.Run(ctx, mplan)\n			}")], [ST]),
 ("S25 a prompt for nothing", [(PG, "	if len(machine) == 0 && installed() && sup == nil {", "	if len(machine) == 0 && installed() && sup == nil && false {")], [ST]),
 ("C1 page 9 does not get page 5's outcome", [(AF, "&stages.SupportStage{Machine: machine, Outcome: outcome,", "&stages.SupportStage{Machine: machine, Outcome: &stages.MachineOutcome{},")], [CMD]),
 ("L1 a second run is told like any other error", [(RU, "	if errors.Is(err, ErrRunning) {\n", "	if errors.Is(err, ErrRunning) && false {\n")], [EL]),
 ("L2 the lock is free before the result is there", [(RU, "	defer lock.Close()\n", "	_ = lock.Close()\n")], [EL]),
 ("L3 two runs can hold the lock", [(LW, "windows.GENERIC_READ|windows.GENERIC_WRITE, 0, sa, how,", "windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, sa, how,")], [EL]),
 ("L4 the note of a run that has ended counts", [(LW, "if name, ok := programOf(n.PID); !ok || !strings.EqualFold(name, n.Program) {", "if name, ok := programOf(n.PID); ok && !strings.EqualFold(name, n.Program) {")], [EL]),
 ("L5 a process with the old id counts", [(LW, "	return err == nil && started.Equal(noted)\n", "	return err == nil && !started.IsZero() && !noted.IsZero()\n")], [EL]),
 ("L6 another program with the old id counts", [(LW, "!ok || !strings.EqualFold(name, n.Program)", "!ok || strings.EqualFold(name, \"\")")], [EL]),
 ("L7 the run leaves its note", [(LW, "	_ = os.Remove(l.note)\n	return l.file.Close()\n", "	return l.file.Close()\n")], [EL]),
 ("L8 without a note the run does not start", [(LW, "	l.tell(noteSDDL)\n	return l, nil\n", "	if l.tell(noteSDDL); !workingAt(dir) {\n		_ = f.Close()\n		return nil, fs.ErrExist\n	}\n	return l, nil\n"), (LW, "	\"io\"\n", "	\"io\"\n	\"io/fs\"\n")], [EL]),
 ("L9 her side does not wait", [(LO, "	for told := false; working(); {", "	for told := false; working() && false; {")], [EL]),
 ("L10 the exit code of a second run says nothing", [(LO, "	if code == ExitRunning {", "	if code == ExitRunning && false {")], [EL]),
 ("P1 the undo goes by her choice", [(FE, "	there := f.Setup.lookForSupport(u)\n	dir, err", "	there := f.Setup.lookForSupport(u)\n	u.Update(func(st *gui.State) { there = supportChosen(st.Consent.Support) })\n	dir, err")], [ST]),
 ("P2 she chose none: the page says nothing is there", [(FW, "			step(supportUnwanted)\n", "			step(\"nicht_gewaehlt\")\n")], [ST]),
 ("P3 not set up anew: the page says nothing is there", [(FW, "		if there {\n			step(supportEarlier)\n", "		if there && false {\n			step(supportEarlier)\n")], [ST]),
 ("P4 refused on page 5: the page says nothing is there", [(FW, "		if there {\n			s.Log.printf(\"fernwartung: not set up anew: %s\", s.Outcome", "		if there && false {\n			s.Log.printf(\"fernwartung: not set up anew: %s\", s.Outcome")], [ST]),
 ("P5 refused on page 9: the page says nothing is there", [(FW, "		if there {\n			s.Log.printf(\"fernwartung: not set up anew: %s\", why", "		if there && false {\n			s.Log.printf(\"fernwartung: not set up anew: %s\", why")], [ST]),
 ("P6 a failed setup always says it left something", [(FW, "	case there:\n		note = noteSupportFailed\n", "	case true:\n		note = noteSupportFailed\n")], [ST]),
 ("P7 no answer counts as nothing there", [(AS, "			there = supportChosen(st.Consent.Support)\n", "			there = false\n")], [ST]),
 ("P8 the removal does not change her choice", [(AS, "			r.Consent.Support = choice\n", "			_ = choice\n")], [ST]),
 ("P9 a removal that left a part counts as done", [(FW, "	choose(gui.SupportNone, StagePartial)\n", "	choose(gui.SupportNone, StageDone)\n")], [ST]),
 ("P10 a cancelled removal changes her choice", [(FW, "		choose(choice, rec.Stages[string(gui.PageFernwartung)])\n", "		_, _ = choice, rec\n")], [ST]),
 ("P11 a no at page 9's prompt counts as done", [(FW, "	case errors.Is(err, elevate.ErrCancelled):\n		return notNow(supportLater, StageWaiting)", "	case errors.Is(err, elevate.ErrCancelled):\n		return notNow(supportLater, StageDone)")], [ST]),
 ("P12 a start passes over support that is there", [(RE, "	return supportThere || rec", "	return rec")], [ST]),
 ("P13 page 5 does not wait for a run at work", [(PG, "	if err := awaitAdmin(ctx, p.Machine, gui.PageProgramme, u, p.Log); err != nil {", "	if err := awaitAdmin(ctx, nil, gui.PageProgramme, u, p.Log); err != nil {")], [ST]),
 ("P14 page 9 does not wait", [(FW, "	if err := awaitAdmin(ctx, s.Machine, gui.PageFernwartung, u, s.Log); err != nil {", "	if err := awaitAdmin(ctx, nil, gui.PageFernwartung, u, s.Log); err != nil {")], [ST]),
 ("P15 the undo does not wait", [(FE, "	if err := awaitAdmin(ctx, f.Machine, gui.PageFertig, u, f.Log); err != nil {", "	if err := awaitAdmin(ctx, nil, gui.PageFertig, u, f.Log); err != nil {")], [ST]),
 ("P16 a second prompt for nothing", [(MA, "	if werr != nil || !waited {", "	if werr != nil || !waited && false {")], [ST]),
 ("P17 after the other run she is not asked", [(MA, "	return m.Run(ctx, p)\n}\n\n// awaitedAdmin", "	return res, err\n}\n\n// awaitedAdmin")], [ST]),
 ("P18 page 5 says it failed while another run works", [(PG, "		note = noteAdminBusy\n", "		_ = noteAdminBusy\n")], [ST]),
 ("P19 page 9 says it failed while another run works", [(FW, "	case errors.Is(err, elevate.ErrRunning):\n		note = noteAdminBusy\n", "	case errors.Is(err, elevate.ErrRunning) && false:\n		note = noteAdminBusy\n")], [ST]),
 ("P20 a removal that did not start counts as one", [(FW, "	case errors.Is(err, elevate.ErrRunning):\n		s.Log.printf(\"fernwartung: removal", "	case false:\n		s.Log.printf(\"fernwartung: removal")], [ST]),
 ("P21 page 5 is a dead end", [(PG, "	case p.failed != nil: // the page", "	case p.failed != nil && false: // the page")], [ST]),
 ("P22 later: the part that waits counts as done", [(PG, "p.Setup.Mark(gui.PageProgramme, StageWaiting)", "p.Setup.Mark(gui.PageProgramme, StageDone)")], [ST]),
 ("P23 page 5 names what is installed as missing", [(PG, '		if step == "" || slices.Contains(failed, step) {', '		if step == "" || slices.Contains(failed, step) || true {')], [ST]),
 ("P24 page 9 is a dead end", [(FW, "		if failed {\n			u.Phase", "		if failed && false {\n			u.Phase")], [ST]),
 ("P25 a check without an answer counts as a private PC", [(MA, 'if strings.EqualFold(str("AzureAdJoined"), "NO") && strings.EqualFold(str("DomainJoined"), "NO") &&', 'if !strings.EqualFold(str("AzureAdJoined"), "YES") && !strings.EqualFold(str("DomainJoined"), "YES") &&')], [ST]),
 ("P26 what went is named as left", [(FE, "			if p.Step == step && !reverted[p] {", "			if p.Step == step {")], [ST]),
 ("P27 the machine's steps are taken for hers", [(FE, 'const undoMachine = "maschine:"', 'const undoMachine = ""')], [ST]),
 ("P28 a machine step that failed is not told", [(FE, "			failed = append(failed, undoMachine+s)\n", "			_ = s\n")], [ST]),
 ("P29 the list says that support is being set up", [(MA, "ID: rowSupport, TextKey: textRemoved})", "ID: rowSupport})")], [ST]),
 ("P30 the list says that long paths are being set up", [(MA, "ID: rowLongPaths, TextKey: textReset})", "ID: rowLongPaths})")], [ST]),
 ("P31 page 10 says all is set up while a part is open", [(FE, "		if rec.Stages[string(p)] != StageDone {\n			return true", "		if rec.Stages[string(p)] != StageDone {\n			return false")], [ST]),
 ("P32 page 10 names the entry of a setup that failed", [(FE, "	info.Help = there && rec.Stages[string(gui.PageFernwartung)] != StagePartial && f", "	info.Help = there && f")], [ST]),
 ("P33 page 10 names the entry by her choice", [(FE, "	info.Help = there && rec", "	info.Help = supportChosen(rec.Consent.Support) && rec")], [ST]),
 ("P34 a new consent forgets that page 10 was reached", [(AS, "		if pg != gui.PageFertig {\n", "		if true {\n")], [ST]),
 ("P35 after a full undo page 10 is still offered", [(AS, "		delete(r.Stages, string(gui.PageFertig))\n", "")], [ST]),
 ("G1 page 9 is not in her run although support is there", [(GC, "!c.st.SupportChosen() && !c.st.SupportThere &&", "!c.st.SupportChosen() &&")], [GUI]),
 ("G2 page 9 leaves her run once support is gone", [(GC, '			c.st.Support.Step == "" && Pages[c.cur] != PageFernwartung {', "			true {")], [GUI]),
 ("G3 a run taken up forgets what is on her PC", [(GS, "	s.Earlier, s.SupportThere = nil, e.SupportThere\n", "	s.Earlier = nil\n")], [GUI]),
 ("G4 a removal of nothing is offered", [(P, "		removable = s.SupportThere\n", "		removable = true\n")], [GUI]),
 ("G5 page 9 failed: no way on", [(P, "		if s.Phases[PageFernwartung] == PhaseFailed {", "		if false {")], [GUI]),
 ("G6 page 5 failed: no way on", [(P, "	waits := s.Programmes.AdminCancelled || s.Programmes.AdminFailed\n", "	waits := s.Programmes.AdminCancelled\n")], [GUI]),
 ("G7 «Später» stays after she has gone on", [(P, "	if waits && s.Phases[PageProgramme] != PhaseDone {", "	if waits {")], [GUI]),
 ("G8 the note is there twice", [(P, "	t.noted = true\n", "")], [GUI]),
 ("G9 page 10 does not look at what is open", [(P, "	case s.Fertig.Open:", "	case s.Fertig.Open && false:")], [GUI]),
 ("G10 page 10 names an entry that is not there", [(P, "	if s.Fertig.Help && !undone {", "	if s.SupportChosen() && !undone {")], [GUI]),
 ("G11 after the undo page 10 says all is set up", [(P, '	undone := s.Undo == "laeuft" || s.Undo == "fertig" || s.Undo == "teilweise" || s.UndoOpen', '	undone := s.Undo == "laeuft" || s.Undo == "fertig"')], [GUI]),
 ("G12 what is left is named twice", [(P, "		if !slices.Contains(names, n) {", "		if !slices.Contains(names, n) || true {")], [GUI]),
 ("G13 a step without a name is left out", [(P, '			n = t.s("rueckgaengig.schritt", map[string]string{"nummer": p.Step})\n', "			continue\n")], [GUI]),
 ("W1 the Start-menu window says something went wrong", [(WS, "		case errors.Is(err, ErrRemovalBusy):\n			after.LastErr = keyBusy\n", "")], [GW]),
 ("W2 it is not told that another run works", [(GG, "	case errors.Is(err, elevate.ErrRunning):\n		return false, fmt.Errorf(\"%w (%v)\", window.ErrRemovalBusy, err)\n", "")], [CMD]),
 ("W3 a start does not look at the PC", [(AF, "	there, err := supportInstalled()\n", "	there, err := false, error(nil)\n")], [CMD]),
 ("W4 no answer counts as nothing there", [(AF, "	if err != nil { // her choice", "	if err != nil && false { // her choice")], [CMD]),
 ("I1 another person's setup is not seen", [(IN, "	there, serr := service()\n	if serr == nil {\n		return there, nil\n	}\n", "	_, serr := service()\n	if serr == nil {\n		return false, nil\n	}\n")], [SU]),
 ("I2 no answer counts as no", [(IN, "	return false, errors.Join(ferr, serr)\n", "	_, _ = errors.Join(ferr, serr), serr\n	return false, nil\n")], [SU]),
 ("R1 a start does not remember the removal", [(AF, "	(&stages.Setup{Log: logf}).RememberRemoval(&rec, there)\n", "")], [CMD]),
 ("R2 a page 9 that has not finished counts", [(AS, " || rec.Stages[string(gui.PageFernwartung)] != StageDone {", " {")], [ST, CMD]),
 ("R3 support that is there counts as removed", [(AS, "	if there || rec.Consent == nil", "	if rec.Consent == nil")], [ST, CMD]),
 ("R4 the removal is not written down", [(AS, "	if err := s.setSupport(setupstate.SupportNone, StageDone); err != nil {", "	if err := error(nil); err != nil {")], [ST, CMD]),
 ("R5 this start still goes by the old choice", [(AS, "	rec.Consent.Support = setupstate.SupportNone\n", "")], [CMD]),
 ("R6 page 5 plans what she removed", [(PG, "		p.Setup.heedRemoval(u)\n", "		p.Setup.lookForSupport(u)\n")], [ST]),
 ("R7 page 9 is marked before anybody looks", [(DR, "		d.Setup.heedRemoval(u) // it goes", "		// it goes")], [ST]),
 ("R8 the pages are not told", [(AS, "	if err == nil && s.RememberRemoval(&rec, there) {\n		u.Update(func(st *gui.State) { st.Consent.Support = gui.SupportNone })\n", "	if err == nil && s.RememberRemoval(&rec, there) {\n")], [ST]),
 ("R9 her choice is written only after the removal", [(FW, "	choose(gui.SupportNone, StagePartial)\n", ""), (FW, "	s.Setup.lookForSupport(u)\n	if err != nil { // the mark", "	s.Setup.lookForSupport(u)\n	choose(gui.SupportNone, StagePartial)\n	if err != nil { // the mark")], [ST]),
 ("R10 a cancelled removal leaves the page unfinished", [(FW, "		choose(choice, rec.Stages[string(gui.PageFernwartung)])\n", "		_ = rec\n		choose(choice, StagePartial)\n")], [ST]),
 ("R11 a finished removal leaves the page unfinished", [(FW, "	if err := s.Setup.Mark(gui.PageFernwartung, StageDone); err != nil {", "	if err := s.Setup.Mark(gui.PageFernwartung, StagePartial); err != nil {")], [ST]),
 ("R12 the removal runs beside the page's own stage", [(FW, "	release, ok := s.claim()\n	if !ok {\n		return \"\", ErrSupportBusy\n	}\n	defer release()\n", "")], [ST]),
 ("R13 page 9 has no state for the wait", [(FW, "gui.SupportStage{Step: supportWaits}", "gui.SupportStage{Step: \"tailscale\"}")], [ST]),
 ("R14 the waiting page offers the removal", [(P, "there is nothing to click.\n		removable = false\n", "there is nothing to click.\n")], [ST, GUI]),
 ("R15 the waiting page speaks of Tailscale", [(P, "	case \"\", \"wartet\":\n", "	case \"?\":\n")], [ST, GUI]),
 ("R16 page 10 does not look for the Start-menu entry", [(FE, " != StagePartial && f.Setup.helpEntry()\n", " != StagePartial\n")], [ST]),
 ("R17 a claim is never given back", [(FW, "		s.busy = false\n", "")], [ST]),
]
part, parts = int(sys.argv[1]), int(sys.argv[2]); want = [str(i) for i in range(len(M)) if i % parts == part]; bad = 0
for i, (name, edits, pks) in enumerate(M):
    if want and str(i) not in want: continue
    kept, red, built, codes = {}, [], "builds", []
    try:
        for f, x, y in edits:
            raw = open(W + f, "rb").read(); kept.setdefault(f, raw)
            t = raw.decode(); crlf = "\r\n" in t; t = t.replace("\r\n", "\n")
            assert t.count(x) == 1, (name, f, t.count(x)); t = t.replace(x, y)
            open(W + f, "wb").write((t.replace("\n", "\r\n") if crlf else t).encode())
        for pk in pks:
            r = subprocess.run(["go", "test", "-count=1", "-p", "1", *pk], cwd=W, capture_output=True, encoding="utf-8", errors="replace", stdin=subprocess.DEVNULL)
            out = r.stdout + r.stderr; codes.append(r.returncode)
            red += [x for x in re.findall(r"--- FAIL: (\S+)", out) if "/" not in x]
            if "build failed" in out or "[setup failed]" in out: built = "DOES NOT BUILD\n" + out[-500:]
    finally:
        for f, raw in kept.items(): open(W + f, "wb").write(raw)
    ok = (not red and not any(codes)) if not edits else (bool(red) and built == "builds")
    bad += not ok
    print(f"{i:2} {'ok ' if ok else 'BAD'} {name}: exit {codes}, {built}; red: {', '.join(red) or 'none'}", flush=True)
print("unexpected:", bad); sys.exit(bool(bad))
