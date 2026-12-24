# The built files against the ones that are out: the same names but for the version, right sums, the same contents by name.
# names.py <dist> <folder with files of v0.4.1> <the real release as JSON>
import hashlib
import json
import pathlib
import sys
import tarfile
import zipfile

dist, old, real = map(pathlib.Path, sys.argv[1:4])
bad = 0
want = sorted(a["name"].replace("0.4.1", "0.4.2") for a in json.loads(real.read_text(encoding="utf-8"))["assets"])
have = sorted(p.name for p in dist.iterdir() if p.is_file() and (p.name.startswith("jules-setup_") or p.name == "checksums.txt"))
print("names:", have, "- the same but for the version" if want == have else f"- WRONG, want {want}")
bad += want != have
for line in (dist / "checksums.txt").read_text().splitlines():
    s, n = line.split()
    ok = hashlib.sha256((dist / n).read_bytes()).hexdigest() == s
    bad += not ok
    print("sum ok   " if ok else "SUM WRONG", n)


def inside(p):
    if p.suffix == ".zip":
        return sorted(zipfile.ZipFile(p).namelist())
    return sorted(tarfile.open(p).getnames())


for o in sorted(old.iterdir()):
    n = dist / o.name.replace("0.4.1", "0.4.2")
    same = inside(o) == inside(n)
    bad += not same
    print(n.name, "holds", inside(n), "as before" if same else f"- WRONG, before {inside(o)}")
notes = dist / "CHANGELOG.md"
print("notes:", repr(notes.read_text(encoding="utf-8")) if notes.exists() else "no CHANGELOG.md")
bad += not notes.exists() or notes.read_text(encoding="utf-8").strip() != "Repairs for Windows. Please update."
sys.exit(bool(bad))
