"""Each part of the change taken out once; a test that names it must go red."""
import subprocess, sys, time
F, P = "internal/stages/fertig.go", "internal/gui/pages.go"
K, O, S = "TestUndoKeepsHerProgramsForTheNextTry", "TestUndoReverseOrder", "TestUndoSaysHowItGoesOn"
M = [
 ("nothing changed", [], []),
 ("her programs go all the same", [(F, "		if again && programs {\n			held = append(held, s.ID)\n			continue\n		}\n", "")], [K, O]),
 ("the administrator's part takes them", [(F, "			if again && (e.Step == planToolchain || e.Step == planPrepare) {\n", "			if false && again {\n")], [K]),
 ("support access waits too", [(F, "			if again && (e.Step == planToolchain || e.Step == planPrepare) {\n", "			if again {\n")], [K]),
 ("a program that stays holds the next one back", [(F, "		again = again || !whatIf && !programs && len(failed) > before\n", "		again = again || !whatIf && len(failed) > before\n")], [K]),
 ("the list waits as well", [(F, "		again = again || !whatIf && !programs && len(failed) > before\n", "		again = true || len(failed) > before\n")], [K, O]),
 ("the page does not name what waits", [(F, "append(leftParts(failed, f.list, reverted), heldParts(held, f.list)...)", "leftParts(failed, f.list, reverted)")], [K]),
 ("the next try still says another try", [(F, "st.UndoFailed, st.UndoAgain = stage, len(mplan) > 0, false, nil, false\n", "st.UndoFailed = stage, len(mplan) > 0, false, nil\n")], [K]),
 ("the page does not say what to do", [(P, "		if s.UndoAgain {\n", "		if false && s.UndoAgain {\n")], [S]),
 ("the button is not the page's first", [(P, ' || s.Undo == "teilweise" && s.UndoAgain)', ")")], [S]),
]
PK = ["./internal/gui/", "./internal/stages/"]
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
