# Each part taken out once; a test that names it must go red. Prints the tests' names and nothing else.
import re, subprocess, sys
PS, SH, MAIN = "scripts/install.ps1", "scripts/install.sh", "cmd/jules-setup/main.go"
A, U, H, S = "TestInstallPs1AtAPrompt", "TestInstallPs1Unattended", "TestTheProgramsHelpNamesHeadless", "TestInstallSh"
WIN = [
 ("the checksum is not compared", PS, [("if ($got -cne $want)", "if ($false)")], A, "a_wrong_checksum$"),
 ("the checksum of the bare program", PS, [("if ($got -cne $want)", "if ($got -cne $want -and $file -like '*.zip')")], A, "a_wrong_checksum_of_the_bare_program$"),
 ("the folder of an earlier download", PS, [("('jules-setup-' + [Guid]::NewGuid().ToString('N'))", "'jules-setup'"), ("New-Item -ItemType Directory -Path $dir", "New-Item -Force -ItemType Directory -Path $dir")], A, "the_bare_program$"),
 ("never --headless", PS, [("{ $start.ArgumentList = '--headless' }", "{ }")], A, "the_zip$"),
 ("always --headless", PS, [(r"-match '(?m)^\s+-headless\b'", "-ne 'x'")], A, "a_zip_without_--headless$"),
 ("waits for everything", PS, [("$p = Start-Process @start\n", "$p = Start-Process @start -Wait\n")], A, "the_zip$"),
 ("Handle is not read", PS, [("        $null = $p.Handle\n", "")], A, "5.1,_the_zip$"),
 ("exit closes the window", PS, [("if ($PSCommandPath) { exit $code }", "exit $code")], A, "the_zip$"),
 ("a file ends with 1 for every failure", PS, [("if ($PSCommandPath) { exit $code }", "")], U, "the_installer_fails$"),
 ("a failure is no failure", PS, [("        throw $failed\n", "")], U, "the_download_fails$"),
 ("the script's variables stay", PS, [("\n& {\n", "\n. {\n")], A, "the_zip$"),
 ("the download stays", PS, [("Remove-Item -LiteralPath $dir -Recurse -Force", "Get-Item -LiteralPath $dir")], A, "the_zip$"),
 ("the GitHub CLI is asked", PS, [("        $file = $null\n", "        $file = $null\n        $null = gh auth token 2>$null\n")], A, "the_zip$"),
 ("the bare program first", PS, [('"jules-setup_[0-9A-Za-z.-]+_windows_$arch\\.zip", \'Jules-Solutions-Installer\\.exe\'', '\'Jules-Solutions-Installer\\.exe\', "jules-setup_[0-9A-Za-z.-]+_windows_$arch\\.zip"')], A, "both:_the_zip$"),
 ("a program anywhere in the zip", PS, [("$exe = Join-Path $out 'jules-setup.exe'", "$exe = (Get-ChildItem $out -Recurse -Filter jules-setup.exe).FullName")], A, "the_program_in_a_folder$"),
 ("the script looks for another word", PS, [(r"-headless\b", r"--headless\b")], H, H + "$"),
 ("the program renames the flag", MAIN, [('flag.Bool("headless"', 'flag.Bool("terminal"')], H, H + "$"),
]
UNIX = [
 ("the checksum is not compared", SH, [('[ "$got" = "$want" ]', "true")], S, "a_wrong_checksum$"),
 ("the download stays", SH, [("trap 'rm -rf \"$dir\"' EXIT\n", "")], S, "the_right_download$"),
 ("the GitHub CLI is asked", SH, [("    os=$(uname", "    gh auth token 2>/dev/null || true\n    os=$(uname")], S, "the_right_download$"),
 ("it runs before its last line", SH, [("main() {\n", "{\n"), ('return "$code"', 'exit "$code"')], S, "half_the_script$"),
 ("the installer's code is lost", SH, [("code=$?", "code=0")], S, "the_right_download$"),
 ("any folder in the archive", SH, [('-C "$dir" jules-setup ||', '-C "$dir" ||'), ('    chmod +x "$dir/jules-setup"\n', '    find "$dir" -name jules-setup -type f -exec mv {} "$dir/jules-setup" \\; 2>/dev/null; chmod +x "$dir/jules-setup"\n')], S, "the_program_in_a_folder$"),
]
def test(run):
    p = subprocess.run(["go", "test", "-count=1", "-run", f"^{run}$", "./scripts"], capture_output=True, text=True, encoding="utf-8", errors="replace")
    return p.returncode, sorted(set(re.findall(r"--- FAIL: (\S+)", p.stdout))), p.stdout + p.stderr
bad = 0
todo = WIN if sys.platform == "win32" else UNIX
for run in dict.fromkeys(t[3] for t in todo):
    code, red, _ = test(run)
    print("ok  " if code == 0 else "BAD ", "nothing taken out:", run, *red); bad += code != 0
for what, path, edits, run, want in todo:
    raw = open(path, "rb").read(); text = raw.decode().replace("\r\n", "\n")
    for a, b in edits:
        if text.count(a) != 1: print("BAD ", what, ": found", text.count(a), "times"); bad += 1
        text = text.replace(a, b)
    open(path, "wb").write(text.encode())
    code, red, out = test(run)
    open(path, "wb").write(raw)
    good = code != 0 and any(re.search(want, r) for r in red)
    print("ok  " if good else "BAD ", what, ":", *(r.replace("TestInstall", "") for r in red), "" if red else out[-600:]); bad += not good
    sys.stdout.flush()
sys.exit(1 if bad else 0)
