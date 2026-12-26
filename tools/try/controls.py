# Each part taken out once; a test that names it must go red.
import re, subprocess, sys
A, S, R, T, K = "internal/elevate/vaultalias.go", "internal/elevate/system_windows.go", "internal/support/remove.go", "internal/support/tasks.go", "internal/support/key.go"
HOLD = "\t\tif err := h.hold(p); err != nil {\n\t\t\treturn err\n\t\t}\n"
CASES = [
 ("part 1", S, "windows.CreateFile(name, windows.FILE_LIST_DIRECTORY|", "windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES|", 0, "TestHold"),
 ("part 2", S, "windows.READ_CONTROL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,", "windows.READ_CONTROL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,", 0, "TestHold"),
 ("part 3", S, "a&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || a&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0", "a&windows.FILE_ATTRIBUTE_DIRECTORY == 0", 0, "TestHold"),
 ("part 4", S, "a&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || a&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0", "a&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0", 0, "TestHold"),
 ("part 5", S, "if err := adminsAlone(h, p); err != nil {", "if err := error(nil); err != nil {", 0, "TestVaultAliasOnlyInFoldersOfAdministrators"),
 ("part 6", S, "if !folderOwners[owner.String()] {", "if false {", 0, "TestVaultAliasOnlyInFoldersOfAdministrators"),
 ("part 7", S, "\t\tswitch ace.Header.AceType {\n\t\tcase windows.ACCESS_DENIED_ACE_TYPE:", "\t\tif ace.Header.AceFlags&8 != 0 {\n\t\t\tcontinue\n\t\t}\n\t\tswitch ace.Header.AceType {\n\t\tcase windows.ACCESS_DENIED_ACE_TYPE:", 0, "TestVaultAliasOnlyInFoldersOfAdministrators"),
 ("part 8", S, "windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA |", "windows.FILE_WRITE_DATA |", 0, "TestVaultAliasOnlyInFoldersOfAdministrators"),
 ("part 9", S, " | windows.GENERIC_ALL", "", 0, "TestVaultAliasOnlyInFoldersOfAdministrators"),
 ("part 10", S, "\tif dacl == nil {\n", "\tif dacl == nil {\n\t\treturn nil\n\t}\n\tif dacl == nil {\n", 0, "TestVaultAliasOnlyInFoldersOfAdministrators"),
 ("part 11", S, "const toChange = windows.FILE_WRITE_DATA |", "const toChange = windows.FILE_LIST_DIRECTORY | windows.FILE_WRITE_DATA |", 0, "TestHold"),
 ("part 12", S, 'SecurityDescriptorFromString("O:BA")', 'SecurityDescriptorFromString("O:BU")', 0, "TestVaultAlias"),
 ("part 13", A, HOLD, "", 0, "TestVaultAlias"),
 ("part 14", A, HOLD, "", 1, "TestVaultAlias"),
 ("part 15", A, "\t\th.releaseFrom(cp) // what is held cannot be removed\n", "", 0, "TestVaultAlias"),
 ("part 16", A, "h.releaseFrom(cp)", "h.releaseAll()", 0, "TestVaultAlias"),
 ("part 17", A, "\tdefer h.releaseAll()\n", "", 0, "TestVaultAlias"),
 ("part 18", A, "case !ok && !strictlyUnder(users, p):", "case false:", 0, "TestVaultAlias"),
 ("part 19", R, "if err := r.m.PrepareTaskFolder(ProfileTaskFolder); err != nil {", "if err := error(nil); err != nil {", 0, "TestRemovalLeavesTheProfileToABootTask"),
 ("part 20", T, 'ProfileTaskFolder  = TaskFolder + " Neustart"', "ProfileTaskFolder  = TaskFolder", 0, "TestRemovalLeavesTheProfileToABootTask"),
 ("part 21", T, "  $s.GetFolder('\\').DeleteFolder('%s', 0)\n}`,\n\t\tsid, ProfileTaskFolder, ProfileTaskName, strings.TrimPrefix(ProfileTaskFolder, `\\`))", "}`,\n\t\tsid, ProfileTaskFolder, ProfileTaskName)", 0, "TestRemovalLeavesTheProfileToABootTask"),
 ("part 22", K, 'var PublicKeyED25519 = ""', 'var PublicKeyED25519 = "AAAAC3NzaC1lZDI1NTE5AAAAIAN1jC5AQ7DE9WuL8CNzYUIsgFrggm2qO/wBmJ"', 0, "TestBuildWithoutTheFlagHasNoKey"),
]
def go():
    r = subprocess.run(["go", "test", "-count=1", "-run", "Alias|Hold|OrdinaryProgram|Removal|ProfileTask|BuildWithout", "./internal/elevate", "./internal/support"], capture_output=True, text=True, encoding="utf-8", errors="replace")
    return r.stdout + r.stderr
n, parts = int(sys.argv[1]), int(sys.argv[2]); CASES = [c for i, c in enumerate(CASES) if i % parts == n]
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
    if not ok: print("      ", re.findall(r"^--- FAIL: \w+|build failed|\.go:\d+:\d+: .*", out, re.M)[:6])
sys.exit(bool(bad))
