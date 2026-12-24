# The script with the real release, in a real terminal.
bad=0
export HOME=$PWD/home TERM=xterm-256color TMPDIR=$PWD/tmp
mkdir -p home tmp
python3 tools/try/screen.py 25 sh -c 'cat scripts/install.sh | sh' | tee screen.txt
if grep -qE 'Full install|to begin' screen.txt; then echo "ok   the terminal installer came up"; else echo "FAIL no installer"; bad=1; fi
sleep 2
if [ -z "$(ls tmp)" ]; then echo "ok   nothing is left"; else echo "FAIL left: $(ls tmp)"; bad=1; fi
curl -fsSL https://raw.githubusercontent.com/Jules-Solutions/jules-installer/main/scripts/install.sh >/dev/null && sh -n scripts/install.sh
for s in dash bash zsh busybox; do command -v $s >/dev/null 2>&1 || continue; [ $s = busybox ] && s="busybox sh"; $s -n scripts/install.sh && echo "ok   $s reads it"; done
exit $bad
