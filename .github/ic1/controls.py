"""Revert controls for the install scripts."""
import subprocess, sys, platform
WIN = platform.system() == "Windows"
P, SH, PS = "./scripts", "scripts/install.sh", "scripts/install.ps1"
if WIN: CTRL = [
 ("the checksum is not compared", PS, "if ($got -cne $want) { throw", "if ($false) { throw", P, "TestInstallPs1"),
 ("an error closes the window", PS, "        $global:LASTEXITCODE = 1\n", "        exit 1\n", P, "TestInstallPs1"),
 ("the variables stay in the window", PS, "\n& {\n", "\n. {\n", P, "TestInstallPs1"),
 ("the download stays", PS, "        Remove-Item -LiteralPath $dir -Recurse -Force -ErrorAction SilentlyContinue\n", "", P, "TestInstallPs1"),
 ("any jules-setup.exe in the zip runs", PS, "$exe = Join-Path $out 'jules-setup.exe'   # at the top of the zip, nowhere else", "$exe = (Get-ChildItem -LiteralPath $out -Filter jules-setup.exe -Recurse | Select-Object -First 1).FullName", P, "TestInstallPs1"),
 ("the bare program is not known", PS, "'Jules-Solutions-Installer\\.exe'", "'Something-Else\\.exe'", P, "TestInstallPs1"),
]
else: CTRL = [
 ("the checksum is not compared", SH, '[ "$got" = "$want" ] || fail', 'true || fail', P, "TestInstallSh"),
 ("half a script runs", SH, 'main() {\n', 'echo "it runs"\nmain() {\n', P, "TestInstallSh"),
 ("the download stays", SH, "    trap 'rm -rf \"$dir\"' EXIT\n", "", P, "TestInstallSh"),
 ("the program's exit code is lost", SH, 'return "$code"', 'return 0', P, "TestInstallSh"),
 ("exec, as before: nobody cleans up", SH, '"$dir/jules-setup" "$@" || code=$?', 'exec "$dir/jules-setup" "$@"', P, "TestInstallSh"),
]
def test(pkg, name):
    p = subprocess.run(["go", "test", "-tags", "integration", "-count=1", "-timeout", "240s", "-run", name, pkg], capture_output=True, text=True, encoding="utf-8", errors="replace")
    return p.returncode, p.stdout + p.stderr
bad = 0
for pkg, name in sorted({(c[4], c[5]) for c in CTRL}):
    rc, out = test(pkg, name)
    if rc or "no tests to run" in out: bad += 1; print("NOT GREEN without a fault:", pkg, name, out[-900:], flush=True)
for name, path, old, new, pkg, run in CTRL:
    raw = open(path, "rb").read(); s = raw.decode().replace("\r\n", "\n")
    if s.count(old) != 1: bad += 1; print("INVALID ", name, "-", s.count(old), "matches", flush=True); continue
    open(path, "wb").write(s.replace(old, new).encode())
    rc, out = test(pkg, run); open(path, "wb").write(raw)
    if "build failed" in out or "setup failed" in out or "[build" in out: bad += 1; print("INVALID ", name, out[-600:], flush=True); continue
    if rc == 0: bad += 1; print("SURVIVED", name, flush=True); continue
    why = next((l.strip() for l in out.splitlines() if "_test.go:" in l), "?")
    print("red     ", name, "|", why[:150], flush=True)
print(f"{len(CTRL)} controls on {platform.system()}, {bad} not as wanted"); sys.exit(bad > 0)
