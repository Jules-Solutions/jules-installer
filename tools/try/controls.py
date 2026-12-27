"""Each part of the change taken out once; a test that names it must go red."""
import subprocess, sys, time
E, X, P = "internal/gate/engine.go", "internal/gate/effects.go", "internal/gui/pages.go"
F, H, N = "TestReadIsFreeWithItsAnswer", "TestHeadStartIsTheWholeWait", "TestEinverstandenNamesTheCopyOfTheOldCache"
M = [
 ("nothing changed", [], []),
 ("a hanging read lets the next one in", [(E, "		v, err := f()\n		busy.Store(false) // before the answer: whoever has it may ask again at once\n", "		busy.Store(false)\n		v, err := f()\n")], [F]),
 ("the engine waits ten head starts", [(E, "	t := time.NewTimer(e.tmo.HeadStart)\n", "	t := time.NewTimer(10 * e.tmo.HeadStart)\n")], [H]),
 ("the guard waits ten head starts", [(X, "		t := time.NewTimer(headStart)\n", "		t := time.NewTimer(10 * headStart)\n")], [H]),
 ("page 10 says what to do after the list", [("internal/i18n/de.toml", "Schliessen Sie Claude Code und klicken Sie nochmals auf «Rückgängig machen». Geht es wieder nicht, rufen Sie Jules an. Geblieben ist: {liste}.", "Geblieben ist: {liste}. Schliessen Sie Claude Code und klicken Sie nochmals auf «Rückgängig machen». Geht es wieder nicht, rufen Sie Jules an.")], ["TestUndoSaysHowItGoesOn"]),
 ("page 4 names every row", [(P, "		case !slices.Contains(names, n): // one program can have several rows: its download, its configuration\n", "		default:\n")], [N]),
]
PK = ["./internal/gate/", "./internal/gui/"]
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
    if not ok: print((r.stdout + r.stderr)[-3000:])
print("unexpected:", bad); sys.exit(bool(bad))
