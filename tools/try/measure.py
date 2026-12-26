"""How often one test of the gate fails on a busy machine, and what the engine says then."""
import collections, os, re, subprocess, sys
E, H = "internal/gate/engine_r2_test.go", "internal/gate/engine_test.go"
def put(f, a, b):
    t = open(f, encoding="utf-8").read(); assert t.count(a) == 1, (f, t.count(a)); open(f, "w", encoding="utf-8").write(t.replace(a, b))
put(E, 'want verbunden with his connection", withAccept, c.State(), c.Rec.Visit)', 'want verbunden with his connection LOGS %q CALLS %v", withAccept, c.State(), c.Rec.Visit, sys.logs, sys.calls)')
def run(name, load, count=1500):
    subprocess.run(["go", "test", "-c", "-o", "/tmp/gate.test", "./internal/gate/"], check=True)
    burn = [subprocess.Popen([sys.executable, "-c", "while True: pass"]) for _ in range(load)]
    try:
        r = subprocess.run(["/tmp/gate.test", "-test.run", "^TestEngineStartsWithLiveConnection$", f"-test.count={count}", "-test.v"], capture_output=True, text=True, cwd="internal/gate")
    finally:
        for b in burn: b.kill()
    said = [l.strip() for l in r.stdout.splitlines() if "LOGS" in l]
    print(f"{name}: load {load}, {r.stdout.count('--- PASS')} passed, {r.stdout.count('--- FAIL')} failed", flush=True)
    for why, n in collections.Counter(re.sub(r".*LOGS (\[.*?\]) CALLS.*", r"\1", l) for l in said).most_common(5): print("     ", n, "x", why[:300])
    for l in said[:2]: print("      e.g.", l[:420])
n = os.cpu_count(); print("processors:", n)
run("as it is", 0); run("as it is", 4 * n); run("as it is", 12 * n)
stall = 'func (f *fakeSystem) SshdStart() error { return f.effect(string(ActSshdStart)) }'
t = open(H, encoding="utf-8").read()
put(H, stall, stall.replace("{ return", "{ time.Sleep(250 * time.Millisecond); return")); run("sshd start takes 250 ms", 0, 3)
open(H, "w", encoding="utf-8").write(t)
put(H, "Effect: 200 * time.Millisecond, Observe: 500 * time.Millisecond, Read: 200 * time.Millisecond", "Effect: 10 * time.Second, Observe: 10 * time.Second, Read: 10 * time.Second")
run("with 10 s in place of 200 ms", 4 * n); run("with 10 s in place of 200 ms", 12 * n)
