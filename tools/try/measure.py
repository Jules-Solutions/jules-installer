"""One test of the gate: one reading late once, and the whole program paused, as a shared machine does it."""
import collections, os, re, signal, subprocess, sys, time, random
E, H = "internal/gate/engine_r2_test.go", "internal/gate/engine_test.go"
def put(f, a, b):
    t = open(f, encoding="utf-8").read(); assert t.count(a) == 1, (f, a, t.count(a)); open(f, "w", encoding="utf-8").write(t.replace(a, b))
put(E, 'want verbunden with his connection", withAccept, c.State(), c.Rec.Visit)', 'want verbunden with his connection LOGS %q CALLS %v HISTORY %+v", withAccept, c.State(), c.Rec.Visit, sys.logs, sys.calls, c.Rec)')
def build(): subprocess.run(["go", "test", "-c", "-o", "/tmp/gate.test", "./internal/gate/"], check=True)
def report(name, out):
    print(f"{name}: {out.count('--- PASS')} passed, {out.count('--- FAIL')} failed", flush=True)
    said = [l.strip() for l in out.splitlines() if "LOGS" in l]
    for why, n in collections.Counter(re.sub(r"^.*?(accept read back \w+: state \w+).*LOGS (\[.*?\]) CALLS (\[.*?\]) HISTORY.*", r"\1 | \2 | \3", l) for l in said).most_common(4): print("     ", n, "x", why[:420])
    for l in said[:1]: print("      record:", l[l.find("HISTORY"):][:700])
ARGS = ["/tmp/gate.test", "-test.run", "^TestEngineStartsWithLiveConnection$", "-test.v"]
base = open(H, encoding="utf-8").read()
for fn, head in {"EventLogRunning": "func (f *fakeSystem) EventLogRunning() bool {\n", "Conns": "func (f *fakeSystem) Conns() ([]TCPConn, error) {\n", "Accepts": "func (f *fakeSystem) Accepts() ([]Accepted, error) {\n"}.items():
    for nth in (1, 2, 3, 10, 19):
        open(H, "w", encoding="utf-8").write(base + f"\nvar late{fn} int\n")
        put(H, head, head + f"\tif late{fn}++; late{fn}%20 == {nth%20} {{\n\t\ttime.Sleep(250 * time.Millisecond)\n\t}}\n"); build()
        report(f"{fn} late at reading {nth}", subprocess.run(ARGS, capture_output=True, text=True, cwd="internal/gate").stdout)
open(H, "w", encoding="utf-8").write(base)
def paused(name, count=4000, seconds=70):
    build(); p = subprocess.Popen(ARGS + [f"-test.count={count}"], stdout=open("/tmp/out.txt", "w"), cwd="internal/gate"); end = time.time() + seconds; n = 0
    while p.poll() is None and time.time() < end:
        time.sleep(random.uniform(0.001, 0.01)); p.send_signal(signal.SIGSTOP); time.sleep(0.3); p.send_signal(signal.SIGCONT); n += 1
    if p.poll() is None: p.kill()
    p.wait(); report(f"{name}, paused {n} times for 300 ms", open("/tmp/out.txt").read())
paused("as it is")
put(H, "Effect: 200 * time.Millisecond, Observe: 500 * time.Millisecond, Read: 200 * time.Millisecond", "Effect: 10 * time.Second, Observe: 10 * time.Second, Read: 10 * time.Second")
paused("with 10 s in place of 200 ms")
