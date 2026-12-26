"""What the gate's tests notice, and how they behave on a machine that stands still now and then."""
import collections, os, random, re, signal, subprocess, sys, time
E, D, L, G, H = "internal/gate/engine.go", "internal/gate/guard.go", "internal/gate/engine_test.go", "internal/workflowpins/gate_test.go", "internal/gate/engine_r2_test.go"
NEW = "		v, err := f()\n		busy.Store(false) // before the answer: whoever has it may ask again at once\n		ch <- result{v, err}\n"
OLD = "		v, err := f()\n		ch <- result{v, err}\n		busy.Store(false)\n"
LATE = "		v, err := f()\n		ch <- result{v, err}\n		time.Sleep(time.Millisecond)\n		busy.Store(false)\n"
FIXLATE = "		v, err := f()\n		busy.Store(false)\n		ch <- result{v, err}\n		time.Sleep(time.Millisecond)\n"
M = [ # name, edits, tests that must go red (none: all green)
 ("nothing changed", [], []),
 ("free only after the answer", [(E, NEW, OLD)], ["TestReadIsFreeWithItsAnswer"]),
 ("free a millisecond after the answer", [(E, NEW, LATE)], ["TestReadIsFreeWithItsAnswer", "TestEngineStartsWithLiveConnection"]),
 ("the goroutine ends late, the reader is free", [(E, NEW, FIXLATE)], []),
 ("a hung read is waited for three times as long", [(E, "	t := time.NewTimer(d)\n", "	t := time.NewTimer(3 * d)\n")], ["TestEngineHungReadCountsAsDeaf"]),
 ("a hung step holds the next one until its deadline", [(E, "	t := time.NewTimer(e.tmo.HeadStart)\n", "	t := time.NewTimer(e.tmo.Effect)\n")], ["TestEngineBlockedRuleKeepsWatchAndLock"]),
 ("the same in the guard", [(D, "	return RunInOrder(steps, headStart, effect)", "	return RunInOrder(steps, effect, effect)")], ["TestGuardRunOrderAndHeadStart"]),
 ("ci.yml: the Mac's image is not asked for", [(G, ', macImage},\n', '},\n')], ["TestGateFaultsAreFound"]),
 ("another image is not looked for", [(G, "			if anotherImage.MatchString(l) &&", "			if false && anotherImage.MatchString(l) &&")], ["TestGateFaultsAreFound"]),
]
def put(edits):
    kept = {}
    for f, a, b in edits:
        t = open(f, encoding="utf-8", newline="").read(); kept.setdefault(f, t); crlf = "\r\n" in t; u = t.replace("\r\n", "\n")
        assert u.count(a) == 1, (f, u.count(a), a); u = u.replace(a, b); open(f, "w", encoding="utf-8", newline="").write(u.replace("\n", "\r\n") if crlf else u)
    return kept
def back(kept):
    for f, t in kept.items(): open(f, "w", encoding="utf-8", newline="").write(t)
PK = ["./internal/gate/", "./internal/workflowpins/"]
bad = 0
if sys.argv[1] == "controls":
    for name, edits, want in M:
        kept = put(edits); t0 = time.time()
        r = subprocess.run(["go", "test", "-short", "-count=1", *PK], capture_output=True, text=True, encoding="utf-8", errors="replace"); back(kept)
        red = {l.split()[2] for l in r.stdout.splitlines() if l.startswith("--- FAIL")}
        ok = ("build failed" not in r.stdout) and (red == set() and r.returncode == 0 if not want else set(want) <= red)
        bad += not ok; print("ok " if ok else "BAD", name, "| red:", ", ".join(sorted(red)) or "none", f"| {time.time()-t0:.0f} s", flush=True)
        if not ok: print(r.stdout[-3000:])
    kept = put(M[1][1]); n = 0   # how surely the first one is noticed
    for _ in range(20): n += subprocess.run(["go", "test", "-count=1", "-run", "TestReadIsFreeWithItsAnswer", PK[0]], capture_output=True).returncode != 0
    back(kept); print("free only after the answer: noticed", n, "of 20"); bad += n < 20
    kept = put(M[2][1] + [(H, 'want verbunden with his connection", withAccept, c.State(), c.Rec.Visit)', 'want verbunden with his connection, closed by %q", withAccept, c.State(), c.Rec.Visit, c.Rec.LastClose)')])
    r = subprocess.run(["go", "test", "-count=1", "-v", "-run", "TestEngineStartsWithLiveConnection", PK[0]], capture_output=True, text=True); back(kept)
    print("free a millisecond late:", (r.stdout + r.stderr)[-900:])
else:  # paused: the engine's tests of this commit and of the one before it, on a machine that stands still for 300 ms again and again
    def paused(seconds=240):
        subprocess.run(["go", "test", "-c", "-o", "/tmp/g.test", PK[0]], check=True); c = collections.Counter(); runs = 0; end = time.time() + seconds
        while time.time() < end:
            p = subprocess.Popen(["/tmp/g.test", "-test.v", "-test.run", "TestEngine|TestGuardRun|TestBounded|TestRead"], stdout=open("/tmp/o.txt", "w"), stderr=subprocess.STDOUT, cwd="internal/gate"); runs += 1
            while p.poll() is None: time.sleep(random.uniform(0.02, 0.15)); p.send_signal(signal.SIGSTOP); time.sleep(0.3); p.send_signal(signal.SIGCONT)
            c.update(re.findall(r"^--- FAIL: (\w+)", open("/tmp/o.txt").read(), re.M))
        return runs, dict(c)
    print("this commit:", *paused(), flush=True); a = paused(1)
    base = sys.argv[2]
    for f in (E, D, L, H, "internal/gate/r2_parts_test.go"): open(f, "wb").write(subprocess.run(["git", "show", f"{base}:{f}"], capture_output=True, check=True).stdout)
    print("before it:", *paused(), flush=True)
print("unexpected:", bad); sys.exit(bool(bad))
