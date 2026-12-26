"""Each numbered part changes one thing in the engine and runs the test, which has to notice. It names the checks by number."""
import os, re, subprocess, sys
W = os.getcwd().replace("\\", "/") + "/"
sys.stdout.reconfigure(encoding="utf-8")
L, S = "engine/windows/lib/JulesLocal.ps1", "engine/windows/steps/45-Install-JulesLocal.ps1"
PRE = "        [IO.File]::WriteAllBytes($cache, (New-Object byte[] 0))   # there already, so the server takes it as it is\n"
OWN = "        JULES_VAULT_ROOT = (Join-Path $own 'vault'); JULES_CONFIG_DIR = (Join-Path $own 'config'); JULES_LOCAL_CACHE_PATH = $cache\n"
KEY = "        JULES_API_KEY = \"kein Schl$([char]0xFC)ssel\"; JULES_API_URL"
M = [
 ("part 0", []),
 ("part 1", [(L, "        if ($f -and (Test-Path -LiteralPath $f -PathType Leaf)) { return $f }\n", "")]),
 ("part 2", [(L, PRE, ""), (L, OWN, "        JULES_LOCAL_CACHE_PATH = $cache\n")]),
 ("part 3", [(L, KEY, "        JULES_API_URL")]),
 ("part 4", [(L, KEY, "        JULES_API_URL"), (L, "    foreach ($k in 'DEVCLI_API_KEY', 'DEVCLI_API_URL', 'DEVCLI_VAULT_PATH', 'JULES_SESSION_ID') {", "    foreach ($k in 'JULES_API_KEY', 'DEVCLI_API_KEY', 'DEVCLI_API_URL', 'DEVCLI_VAULT_PATH', 'JULES_SESSION_ID') {")]),
 ("part 5", [(L, "        r[\"waiting\"] = b.execute(\"UPDATE write_back_queue SET last_error = '__dead__' WHERE", "        r[\"waiting\"] = b.execute(\"UPDATE write_back_queue SET last_error = last_error WHERE")]),
 ("part 6", [(L, "print(\"COPY \" + json.dumps(r))\n", "if r[\"state\"] == \"copied\":\n    old.unlink()\nprint(\"COPY \" + json.dumps(r))\n")]),
 ("part 7", [(L, "                p.unlink()\n", "                pass\n")]),
 ("part 8", [(L, "        r[\"state\"] = \"damaged\"\nfinally:", "        r[\"state\"] = \"failed\"\nfinally:"), (L, "                r[\"state\"], r[\"error\"] = \"damaged\",", "                r[\"state\"], r[\"error\"] = \"failed\",")]),
 ("part 9", [(S, "elseif ($c.State -ne 'there') { Add-Report 'MISS'", "elseif ($c.State -ne 'there') { Add-Report 'NOTE'")]),
 ("part 10", [(S, "elseif (($wal -and $wal.Length) -or -not (Test-Path -LiteralPath $cacheRec.old) -or (Get-FileSha $cacheRec.path) -ne $cacheRec.sha) {", "elseif ($false) {")]),
 ("part 11", [(S, "            Remove-Item -LiteralPath $cacheRec.path -Force\n", "")]),
 ("part 12", [(S, "@($p.VaultPath, (Get-JulesLocalConfigVault $cfgFiles))", "@($p.VaultPath)")]),
 ("part 13", [(L, "        Remove-Item -LiteralPath $own -Recurse -Force -ErrorAction SilentlyContinue\n", "")]),
 ("part 14", [(S, "        . $planOldCache\n        if (-not", "        if (-not")]),
 ("part 15", [(S, "    if ($WhatIfPreference) { . $planOldCache }\n", "    if ($WhatIfPreference) { }\n")]),
 ("part 16", [(L, "a.backup(b)", "[b.execute(s) for (s,) in a.execute(\"SELECT sql FROM sqlite_master WHERE sql IS NOT NULL AND name NOT LIKE 'sqlite_%'\").fetchall()]")]),
 ("part 17", "609b4481"),
 ("part 18", "37f7e261"),
 ("part 19", "609b4481"),
 ("part 20", [(L, "        if ([Console]::InputEncoding.GetPreamble().Length) {", "        if ($false) {")]),
]
shell, part, parts = sys.argv[1], int(sys.argv[2]), int(sys.argv[3]); bad = 0
for i, (name, edits) in enumerate(M):
    if i % parts != part: continue
    kept = {}
    try:
        if isinstance(edits, str):
            for f in (L, S):
                kept[f] = open(W + f, "rb").read()
                old = subprocess.run(["git", "show", f"{edits}:{f}"], cwd=W, capture_output=True, check=True).stdout
                open(W + f, "wb").write(old.replace(b"\r\n", b"\n").replace(b"\n", b"\r\n"))
        for f, x, y in () if isinstance(edits, str) else edits:
            raw = open(W + f, "rb").read(); kept.setdefault(f, raw)
            t = raw.decode(); crlf = "\r\n" in t; t = t.replace("\r\n", "\n")
            assert t.count(x) == 1, (name, f, t.count(x)); t = t.replace(x, y)
            open(W + f, "wb").write((t.replace("\n", "\r\n") if crlf else t).encode())
        r = subprocess.run([shell, "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", "engine/windows/tools/Test-JulesLocalOldCache.ps1"], cwd=W, capture_output=True, encoding="utf-8", errors="replace", stdin=subprocess.DEVNULL)
    finally:
        for f, raw in kept.items(): open(W + f, "wb").write(raw)
    said = [l[:4] for l in r.stdout.splitlines() if l.startswith(("PASS", "FAIL"))]
    red = [n for n, l in enumerate(said, 1) if l == "FAIL"]
    ok = (r.returncode == 0 and not red) if not edits else (r.returncode == 1 and bool(red))
    bad += not ok
    last = next((l for l in reversed(r.stdout.splitlines()) if l.strip()), "")
    print(f"{'ok ' if ok else 'BAD'} {name}: exit {r.returncode}, {len(said)} checks, noticed by {' '.join(map(str, red)) or 'none'}; {last}", flush=True)
    if not edits and not ok: print(r.stdout[-9000:] + r.stderr[-2000:], flush=True)
print("unexpected:", bad); sys.exit(bool(bad))
