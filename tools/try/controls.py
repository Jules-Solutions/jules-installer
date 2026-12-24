# Each part taken out once; a test that names it must go red.
import re, subprocess, sys
A, S, R, T, K = "internal/elevate/vaultalias.go", "internal/elevate/system_windows.go", "internal/support/remove.go", "internal/support/tasks.go", "internal/support/key.go"
HOLD = "\t\tif err := h.hold(p); err != nil {\n\t\t\treturn err\n\t\t}\n"
CASES = [
 ("held by a look alone", S, "windows.CreateFile(name, windows.FILE_LIST_DIRECTORY,", "windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,", 0, "TestVaultAliasHoldsTheFoldersAboveTheLink"),
 ("shared with who wants to move it", S, "windows.FILE_LIST_DIRECTORY, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,", "windows.FILE_LIST_DIRECTORY, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,", 0, "TestVaultAliasHoldsTheFoldersAboveTheLink"),
 ("a link can be held", S, "a&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || a&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0", "a&windows.FILE_ATTRIBUTE_DIRECTORY == 0", 0, "TestHoldRefusesALink"),
 ("a file can be held", S, "a&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || a&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0", "a&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0", 0, "TestHoldRefusesALink"),
 ("the step holds nothing", A, HOLD, "", 0, "TestVaultAliasHoldsTheFoldersAboveTheLink"),
 ("the undo holds nothing", A, HOLD, "", 1, "TestVaultAliasHoldsTheFoldersAboveTheLink"),
 ("the undo does not let go of what it removes", A, "\t\th.releaseFrom(cp) // what is held cannot be removed\n", "", 0, "TestVaultAliasHoldsTheFoldersAboveTheLink"),
 ("the undo lets go of everything at once", A, "h.releaseFrom(cp)", "h.releaseAll()", 0, "TestVaultAlias"),
 ("the step never lets go", A, "\tdefer h.releaseAll()\n", "", 0, "TestVaultAlias"),
 ("a missing profiles folder is made", A, "case !ok && !strictlyUnder(users, p):", "case false:", 0, "TestVaultAlias"),
 ("the restart task's folder is taken as it is", R, "if err := r.m.PrepareTaskFolder(ProfileTaskFolder); err != nil {", "if err := error(nil); err != nil {", 0, "TestRemovalLeavesTheProfileToABootTask"),
 ("the restart task lies in the gate's folder", T, 'ProfileTaskFolder  = TaskFolder + " Neustart"', "ProfileTaskFolder  = TaskFolder", 0, "TestRemovalLeavesTheProfileToABootTask"),
 ("the restart task leaves its folder", T, "  $s.GetFolder('\\').DeleteFolder('%s', 0)\n}`,\n\t\tsid, ProfileTaskFolder, ProfileTaskName, strings.TrimPrefix(ProfileTaskFolder, `\\`))", "}`,\n\t\tsid, ProfileTaskFolder, ProfileTaskName)", 0, "TestRemovalLeavesTheProfileToABootTask"),
 ("a key in the source", K, 'var PublicKeyED25519 = ""', 'var PublicKeyED25519 = "AAAAC3NzaC1lZDI1NTE5AAAAIAN1jC5AQ7DE9WuL8CNzYUIsgFrggm2qO/wBmJ"', 0, "TestBuildWithoutTheFlagHasNoKey"),
]
def go():
    r = subprocess.run(["go", "test", "-count=1", "-run", "Alias|Hold|Removal|ProfileTask|BuildWithout", "./internal/elevate", "./internal/support"], capture_output=True, text=True, encoding="utf-8", errors="replace")
    return r.stdout + r.stderr
base = go()
if "FAIL" in base: print(base); sys.exit("not green to begin with")
print("ok   nothing: green", flush=True)
bad = 0
for what, path, old, new, nth, test in CASES:
    raw = open(path, encoding="utf-8", newline="").read(); text = raw.replace("\r\n", "\n")
    at = -1
    for _ in range(nth + 1): at = text.find(old, at + 1)
    if at < 0: print("BAD ", what, ": not planted"); bad += 1; continue
    open(path, "w", encoding="utf-8", newline="").write(text[:at] + new + text[at + len(old):])
    out = go(); open(path, "w", encoding="utf-8", newline="").write(raw)
    red = sorted(set(re.findall(r"^--- FAIL: (\w+)", out, re.M)))
    ok = any(r.startswith(test) for r in red) and "build failed" not in out
    bad += not ok
    print("ok  " if ok else "BAD ", what, ":", " ".join(red) or "green", flush=True)
    if not ok: print(out[:1500])
sys.exit(bool(bad))
