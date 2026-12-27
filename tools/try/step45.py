"""Each part of the undo of step 45 taken out once; the assertions that name it must go red, and nothing else."""
import subprocess, sys, time
L, T = "engine/windows/lib/JulesLocal.ps1", "engine/windows/steps/45-Install-JulesLocal.ps1"
STAY, READ, DRIVE, LIST, UV, SHOW = "what is not left over stays", "a start file nobody may read", "on a drive that is not there", "nobody may list", "uv does not name", "Windows does not show"
ENV, LOCKED = '"not installed" with the environment still there', "a start file that cannot go"
M = [
 ("nothing changed", [], []),
 ("whether the Python is there is not asked", [(L, " -or $states -contains 'there') { continue }", ") { continue }")], [STAY]),
 ("the bare words are enough", [(L, "'(?i)(?:[a-z]:|", "'(?i)(?:|[a-z]:|"), (L, "+)\\\\(?:[^", "+)(?:\\\\)(?:[^")], [STAY]),
 ("a file nobody may read is nothing", [(L, "if ($null -eq $text) { [pscustomobject]@{ Path = $f.FullName; Known = $false }; continue }", "if ($null -eq $text) { continue }")], [READ]),
 ("a drive that is not there is a Python that is gone", [(L, "    if ([IO.Directory]::Exists([IO.Path]::GetPathRoot($Path))) { return 'gone' }\n    return 'unknown'\n", "    return 'gone'\n")], [DRIVE]),
 ("a folder nobody may list is empty", [(L, "    catch { return [pscustomobject]@{ Path = $Layout.BinDir; Known = $false } }", "    catch { return }")], [LIST]),
 ("an environment uv does not name is gone", [(T, "$envState = 'unknown'; if ($envDir)", "$envState = 'gone'; if ($envDir)")], [UV]),
 ("no right to look means gone", [(L, "    catch { return 'unknown' }\n", "    catch { return 'gone' }\n")], [SHOW]),
 ("the disk is not asked", [(T, "elseif ($left.Count -or $unseen.Count) {", "elseif ($false) {")], [READ, DRIVE, LIST, UV, SHOW, ENV, LOCKED]),
 ("the start files stay", [(T, "                else { foreach ($f in @(Get-JulesLocalLaunchers $layout | Where-Object { $_.Known })) {", "                elseif ($false) { foreach ($f in @(Get-JulesLocalLaunchers $layout | Where-Object { $_.Known })) {")], [STAY]),
]
def put(edits):
    kept = {}
    for f, a, b in edits:
        t = open(f, encoding="utf-8", newline="").read(); kept.setdefault(f, t); crlf = "\r\n" in t; u = t.replace("\r\n", "\n")
        assert u.count(a) == 1, (f, u.count(a), a); u = u.replace(a, b); open(f, "w", encoding="utf-8", newline="").write(u.replace("\n", "\r\n") if crlf else u)
    return kept
def back(kept):
    for f, t in kept.items(): open(f, "w", encoding="utf-8", newline="").write(t)
if sys.argv[1] == "check":
    for n, e, w in M: back(put(e))
    print(len(M), "apply"); sys.exit()
bad = 0
for name, edits, want in M:
    kept = put(edits); t0 = time.time()
    r = subprocess.run([sys.argv[1], "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", "engine/windows/tools/Test-JulesLocalHolders.ps1"], capture_output=True, text=True, encoding="utf-8", errors="replace")
    back(kept)
    red = [l for l in r.stdout.splitlines() if "ASSERT FAIL" in l]; good = r.stdout.count("ASSERT OK")
    ok = (not red and r.returncode == 0 and good > 40) if not want else r.returncode == 1 and all(any(w in l for l in red) for w in want)
    bad += not ok; print("ok " if ok else "BAD", name, f"| {good} ok, {len(red)} red | {time.time()-t0:.0f} s", flush=True)
    for l in red: print("     ", l.strip()[:420], flush=True)
    if not ok: print((r.stdout + r.stderr)[-2500:])
print("unexpected:", bad); sys.exit(bool(bad))
