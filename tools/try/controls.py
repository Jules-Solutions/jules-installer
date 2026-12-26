"""Each name of the release changed once: the test that holds the names must go red."""
import subprocess, sys
Y = ".goreleaser.yaml"; T = "scripts/install.ps1"
M = [
 ("nothing changed", Y, "", "", False),
 ("the program without a zip is missing", Y, "      - binary\n", "      - zip\n", True),
 ("another name for the page's file", Y, "'Jules-Solutions-Installer{{", "'Jules-Setup{{", True),
 ("both programs under one name", Y, '{{ if ne .Arch "amd64" }}-{{ .Arch }}{{ end }}', "", True),
 ("the other systems without an archive too", Y, "    ids:\n      - jules-setup-windows\n\nchecksum", "    ids:\n      - jules-setup\n      - jules-setup-windows\n\nchecksum", True),
 ("the Windows zips are gone", Y, "    format_overrides:\n      - goos: windows\n        formats:\n          - zip\n", "", True),
 ("no Mac on Intel", Y, "      - linux\n      - darwin\n", "      - linux\n", True),
 ("another name for the list", Y, 'name_template: "checksums.txt"', 'name_template: "sha256.txt"', True),
 ("the Windows script asks for another file", T, "jules-setup_*_windows_${arch}.zip", "installer_*_windows_${arch}.zip", True),
]
bad = 0
for name, f, a, b, red in M:
    raw = open(f, encoding="utf-8", newline="").read(); s = raw.replace("\r\n", "\n"); assert not a or s.count(a) == 1, (name, s.count(a))
    if len(sys.argv) > 1: continue
    open(f, "w", encoding="utf-8", newline="").write(s.replace(a, b) if a else raw)
    r = subprocess.run(["go", "test", "-count=1", "-run", "TestReleaseHoldsWhatIsAskedFor|TestReleaseConfig", "./cmd/jules-setup/"], capture_output=True, text=True, encoding="utf-8", errors="replace")
    open(f, "w", encoding="utf-8", newline="").write(raw)
    ok = (r.returncode != 0 and "--- FAIL: TestRelease" in r.stdout) == red and "build failed" not in r.stdout
    bad += not ok; print("ok " if ok else "BAD", name, "| red" if r.returncode else "| green", flush=True)
    if not ok: print((r.stdout + r.stderr)[-1500:])
print(len(M), "apply" if len(sys.argv) > 1 else "ran", "| unexpected:", bad); sys.exit(bool(bad))
