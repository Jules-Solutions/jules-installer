"""The stand-in as a package, for one try: its key store asks the system."""
import hashlib, pathlib, re, subprocess, sys
src = pathlib.Path("engine/windows/tools/stand-in/jules_local")
(src / "key_store.py").write_text('''import ctypes
from ctypes import wintypes as w


class CRED(ctypes.Structure):
    _fields_ = [("Flags", w.DWORD), ("Type", w.DWORD), ("TargetName", w.LPWSTR), ("Comment", w.LPWSTR), ("LastWritten", w.FILETIME), ("Size", w.DWORD), ("Blob", ctypes.POINTER(ctypes.c_ubyte))]


def platform_key_lookup():
    p = ctypes.POINTER(CRED)()
    if not ctypes.WinDLL("advapi32").CredReadW("jules-local/platform-api-key", 1, 0, ctypes.byref(p)):
        return None, "os-store:miss"
    return ctypes.string_at(p.contents.Blob, p.contents.Size).decode(), "os-store"
''', encoding="utf-8")
t = open("engine/windows/tools/Test-JulesLocalOldCache.ps1", encoding="utf-8-sig").read()
tool = re.search(r"\[IO\.File\]::WriteAllText\(\$tool, @'\r?\n(.*?)\r?\n'@", t, re.S).group(1)
open(sys.argv[1] + ".py", "w", encoding="utf-8").write(tool)
subprocess.run([sys.executable, sys.argv[1] + ".py", "vendor", str(src), sys.argv[1]], check=True)
