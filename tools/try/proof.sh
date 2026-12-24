# On a throwaway Linux: the public install line fetches the built 0.4.2 and starts it, and the released v0.4.1 says by
# itself that 0.4.2 is there. GitHub is played by standin.py for this machine alone.
bad=0
check() {
  if [ "$2" = 0 ]; then echo "ok   $1"; else
    echo "FAIL $1"
    bad=1
  fi
}
mkdir new old home
tar xzf out/jules-setup_0.4.2_linux_amd64.tar.gz -C new
tar xzf out/old/jules-setup_0.4.1_linux_amd64.tar.gz -C old
export HOME=$PWD/home TERM=xterm-256color
echo "old: $(old/jules-setup --version)"
echo "new: $(new/jules-setup --version)"
new/jules-setup --version | grep -q '\b0\.4\.2\b'
check "the built file says 0.4.2" $?
curl -fsSL https://auth.jules.solutions/install -o live.sh
curl -fsSL https://raw.githubusercontent.com/Jules-Solutions/jules-installer/main/scripts/install.sh | cmp - live.sh
check "the advertised address serves main's install.sh" $?
openssl req -x509 -newkey rsa:2048 -nodes -keyout key.pem -out cert.pem -days 2 -subj /CN=stand-in \
  -addext subjectAltName=DNS:api.github.com,DNS:github.com 2>/dev/null
sudo cp cert.pem /usr/local/share/ca-certificates/standin.crt
sudo update-ca-certificates >/dev/null
sudo python3 tools/try/standin.py out cert.pem key.pem out/release.json requests.txt &
echo '127.0.0.1 api.github.com github.com' | sudo tee -a /etc/hosts >/dev/null
sleep 3
echo '--- the public install line'
python3 tools/try/screen.py 15 sh live.sh | tee line.txt
grep -q '^200 github.com/Jules-Solutions/jules-installer/releases/download/v0.4.2/jules-setup_0.4.2_linux_amd64.tar.gz' requests.txt
check "it fetched the built file" $?
grep -q 'Jules' line.txt
check "the installer's screen came up" $?
echo '--- the released v0.4.1, once 0.4.2 is out'
python3 tools/try/screen.py 9 old/jules-setup | tee notice.txt
grep -qE 'Update available: v0\.4\.2 \(current: v?0\.4\.1\)' notice.txt
check "it says that 0.4.2 is there" $?
echo '--- control: 0.4.2 itself'
python3 tools/try/screen.py 9 new/jules-setup | tee self.txt
grep -q 'Jules' self.txt && ! grep -q 'Update available' self.txt
check "its screen came up and it says nothing of an update" $?
echo '--- what the stand-in was asked'
cat requests.txt
sudo pkill -f standin.py
exit $bad
