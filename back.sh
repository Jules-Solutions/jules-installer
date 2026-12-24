# The public line as a person types it, and what the version before says. Nothing here stands in for anything.
bad=0
check() { if [ "$2" = 0 ]; then echo "ok   $1"; else echo "FAIL $1"; bad=1; fi; }
export HOME=$PWD/home TERM=xterm-256color
mkdir -p home 0.4.1 0.4.2
os=$(uname -s | tr '[:upper:]' '[:lower:]')
for v in 0.4.1 0.4.2; do curl -fsSL "https://github.com/Jules-Solutions/jules-installer/releases/download/v$v/jules-setup_${v}_${os}_amd64.tar.gz" | tar xz -C $v; done
echo '--- the public line'
python3 screen.py 25 sh -c 'curl -fsSL https://auth.jules.solutions/install | sh' | tee line.txt
grep -q 'Version: v0.4.2' line.txt; check "it names v0.4.2" $?
grep -qE 'to begin|Full install' line.txt; check "the installer came up" $?
got=$(sed -n 's/.*Downloaded to: \([^ ]*jules-setup\).*/\1/p' line.txt | tr -d '\r' | head -1)
cmp -s "$got" 0.4.2/jules-setup; check "the file is the one of the release" $?
"$got" --version | grep -q '\b0\.4\.2\b'; check "it says 0.4.2" $?
echo '--- the version before'
python3 screen.py 10 0.4.1/jules-setup | tee before.txt
grep -qE 'Update available: v0\.4\.2 \(current: v?0\.4\.1\)' before.txt; check "it says that v0.4.2 is there" $?
echo '--- this version'
python3 screen.py 10 0.4.2/jules-setup | tee self.txt
grep -q Jules self.txt && ! grep -q 'Update available' self.txt; check "its screen came up and it says nothing of an update" $?
exit $bad
