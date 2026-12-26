"""Each part of the change taken out once; a test that names it must go red."""
import subprocess, sys, time
R, U, A, P, F, G, C = "internal/setupstate/removal.go", "internal/setupstate/setupstate.go", "internal/stages/after.go", "internal/stages/programme.go", "internal/stages/fernwartung.go", "cmd/jules-setup/gate.go", "cmd/jules-setup/after.go"
NT, WT, RT, CT = "TestRemovalNotedByTheStartMenu", "TestDispatchSubcommandWindow", "TestNoteRemoval", "TestRemovalWithoutARecord"
M = [
 ("nothing changed", [], []),
 ("the note is not read", [(U, "removedSince(path, r.Consent); since {\n", "removedSince(path, r.Consent); since && false {\n")], [RT, NT, WT]),
 ("an earlier note counts too", [(R, "	return true, err == nil && at.After(yes)\n", "	return true, err == nil && !yes.IsZero() && !at.IsZero()\n")], [RT, NT]),
 ("a note stays after a later consent", [(U, "		old = noted && !since\n", "		old = noted && !since && false\n")], [RT, "TestUpdateTakesOnlyANoteItHasRead"]),
 ("a note stays after the undo", [(U, "	old := r.Consent == nil || r.Consent.Support == SupportNone\n", "	old := r.Consent != nil && r.Consent.Support == SupportNone\n"), (U, "	if !old {\n", "	if !old && r.Consent != nil {\n")], [RT]),
 ("a note without a consent", [(R, "	if r.Consent == nil || r.Consent.Support == SupportNone {\n", "	if r.Consent != nil && r.Consent.Support == SupportNone {\n")], ["TestNoteRemovalWithoutAConsent"]),
 ("the note is written into the record", [(R, "	note := removalPath(path)\n", "	note := path\n")], [RT]),
 ("the note's text is not checked", [(R, "	if json.Unmarshal(b, &n) != nil {\n		return true, false\n	}\n	at, err := time.Parse(time.RFC3339Nano, n.At)\n	if err != nil {\n		return true, false\n	}\n", "	_ = json.Unmarshal(b, &n)\n	at, err := time.Parse(time.RFC3339Nano, n.At)\n	if err != nil {\n		return true, true\n	}\n")], ["TestNoteThatDoesNotRead"]),
 ("the note stays when the record says it itself", [(U, "	old := r.Consent == nil || r.Consent.Support == SupportNone\n", "	old := r.Consent == nil\n")], [RT, NT, "TestEarlierRun"]),
 ("Update takes a note away without having read one", [(U, "		old = noted && !since\n", "		_, old = noted, !since\n")], ["TestUpdateTakesOnlyANoteItHasRead"]),
 ("a removal declined on page 9 forgets the one before", [(F, "		choice = rec.Consent.Support // her window in the Start menu may have noted a removal since this page opened\n", "		_ = rec\n")], ["TestRemovalDeclinedAfterTheStartMenu"]),
 ("a PC that does not answer takes the note over, on the pages", [(A, "s.RememberRemoval(&rec, there || !answered)", "s.RememberRemoval(&rec, there || !answered && false)")], [NT]),
 ("the same at the start", [(C, "RememberRemoval(&rec, there || lookErr != nil)", "RememberRemoval(&rec, there)")], ["TestEarlierRun"]),
 ("the record never takes the note over", [(A, "	if rec.Removed {\n", "	if false && rec.Removed {\n")], [NT, "TestEarlierRun"]),
 ("it takes it over while something is still there", [(A, "	if there || rec.Consent == nil {\n		return false\n	}\n	if rec.Removed {\n", "	if rec.Consent == nil {\n		return false\n	}\n	if rec.Removed {\n")], [NT, "TestEarlierRun"]),
 ("taking back too late is an error", [(R, "		if err := os.Remove(note); !errors.Is(err, os.ErrNotExist) {\n", "		if err := os.Remove(note); err != nil {\n")], [RT]),
 ("the open program goes by what it knew", [(A, "	if s.RememberRemoval(&rec, there || !answered) || rec.Consent != nil && rec.Consent.Support == setupstate.SupportNone {\n", "	if s.RememberRemoval(&rec, there || !answered) {\n")], [NT]),
 ("page 5 does not look again after her programs", [(P, "	if p.Machine != nil {\n		p.Setup.heedRemoval(u) // her programs took their time, and she may have removed support access meanwhile\n	}\n", "")], [NT]),
 ("the note comes after the removal", [(G, "	takeBack, err := noteRemoval()\n	if err != nil { // the removal is what she asked for, and goes on\n		fmt.Fprintf(stderr, \"gate window: her choice: %v\\n\", err)\n	}\n	res, err := removeElevated(context.Background())\n", "	res, err := removeElevated(context.Background())\n	takeBack, nerr := noteRemoval()\n	if nerr != nil {\n		fmt.Fprintf(stderr, \"gate window: her choice: %v\\n\", nerr)\n	}\n")], [WT]),
 ("a removal that did not run leaves the note", [(G, "	if errors.Is(err, elevate.ErrCancelled) || errors.Is(err, elevate.ErrRunning) {\n", "	if false && errors.Is(err, elevate.ErrRunning) {\n")], [WT]),
 ("a removal that failed takes the note back", [(G, "	if errors.Is(err, elevate.ErrCancelled) || errors.Is(err, elevate.ErrRunning) {\n", "	if err != nil {\n")], [WT]),
 ("a record that does not read stops the removal", [(G, "		fmt.Fprintf(stderr, \"gate window: her choice: %v\\n\", err)\n	}\n	res, err", "		return false, err\n	}\n	res, err")], [CT]),
]
PK = ["./internal/setupstate/", "./internal/stages/", "./cmd/jules-setup/"]
def put(edits):
    kept = {}
    for f, a, b in edits:
        t = open(f, encoding="utf-8", newline="").read(); kept.setdefault(f, t); crlf = "\r\n" in t; u = t.replace("\r\n", "\n")
        assert u.count(a) == 1, (f, u.count(a), a); u = u.replace(a, b); open(f, "w", encoding="utf-8", newline="").write(u.replace("\n", "\r\n") if crlf else u)
    return kept
if len(sys.argv) > 1 and sys.argv[1] == "check":
    for n, e, w in M:
        k = put(e)
        for f, t in k.items(): open(f, "w", encoding="utf-8", newline="").write(t)
    print(len(M), "apply"); sys.exit()
bad = 0
for name, edits, want in M:
    kept = put(edits); t0 = time.time()
    r = subprocess.run(["go", "test", "-short", "-count=1", *PK], capture_output=True, text=True, encoding="utf-8", errors="replace")
    for f, t in kept.items(): open(f, "w", encoding="utf-8", newline="").write(t)
    red = {l.split()[2] for l in r.stdout.splitlines() if l.startswith("--- FAIL")}
    ok = "build failed" not in r.stdout + r.stderr and (red == set() and r.returncode == 0 if not want else set(want) <= red)
    bad += not ok; print("ok " if ok else "BAD", name, "| red:", ", ".join(sorted(red)) or "none", f"| {time.time()-t0:.0f} s", flush=True)
    if not ok: print((r.stdout + r.stderr)[-2500:])
print("unexpected:", bad); sys.exit(bool(bad))
