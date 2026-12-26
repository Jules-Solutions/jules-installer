"""Each rule taken out once: a test that names it has to go red."""
import subprocess, sys
G, N = "internal/workflowpins/gate_test.go", "tools/nightly/main.go"
M = [
 ("nothing changed", []),
 ("a night that was told counts again", [(N, "		if r.ID <= told {\n			break\n		}\n", "")]),
 ("the told night is not handed on", [(N, "g.goneSince(n, self, before.Run)", "g.goneSince(n, self, 0)")]),
 ("nothing is remembered from a closed issue", [(N, "	if is != nil {\n		before = recall(is.Body)\n	}\n", "")]),
 ("exclude is not looked for", [(G, "			if !comment(l) && leftOut.MatchString(l) {", "			if false && !comment(l) && leftOut.MatchString(l) {")]),
 ("exclude in a comment counts", [(G, "			if !comment(l) && leftOut.MatchString(l) {", "			if leftOut.MatchString(l) {")]),
 ("ci.yml: which machine runs is not read", [(G, ', "runs-on: ${{ matrix.image || matrix.os }}"},', "},")]),
 ("integration.yml: which machine runs is not read", [(G, '	"integration.yml":     {"os: [ubuntu-latest, macos-latest, windows-latest]", "runs-on: ${{ matrix.os }}"},', '	"integration.yml":     {"os: [ubuntu-latest, macos-latest, windows-latest]"},')]),
 ("support-machine.yml: which machine runs is not read", [(G, '	"support-machine.yml": {"runs-on: ${{ matrix.os }}", ', '	"support-machine.yml": {')]),
]
bad = 0
for name, edits in M:
    kept = {}
    for f, x, y in edits:
        t = open(f, encoding="utf-8", newline="").read(); kept.setdefault(f, t)
        assert t.count(x) == 1, (name, t.count(x)); open(f, "w", encoding="utf-8", newline="").write(t.replace(x, y))
    built = subprocess.run(["go", "vet", "./internal/workflowpins/", "./tools/nightly/"], capture_output=True, text=True)
    r = subprocess.run(["go", "test", "-count=1", "./internal/workflowpins/", "./tools/nightly/"], capture_output=True, text=True)
    for f, t in kept.items(): open(f, "w", encoding="utf-8", newline="").write(t)
    red = sorted({l.split()[2] for l in r.stdout.splitlines() if l.lstrip().startswith("--- FAIL")})
    ok = built.returncode == 0 and ((r.returncode == 0 and not red) if not edits else (r.returncode == 1 and bool(red)))
    bad += not ok
    print("ok " if ok else "BAD", name, "| exit", r.returncode, "| red:", ", ".join(red) or "none", flush=True)
    if not ok: print(built.stderr[-1500:], r.stdout[-3000:], r.stderr[-1500:])
print("unexpected:", bad); sys.exit(bool(bad))
