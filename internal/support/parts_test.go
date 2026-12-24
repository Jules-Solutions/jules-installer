package support

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

func TestKeyLine(t *testing.T) {
	blob := testKeyBlob(t)
	line, err := KeyLine(blob)
	if err != nil || line != "ssh-ed25519 "+blob+" "+KeyComment {
		t.Fatalf("permit: %q %v", line, err)
	}
	wire := func(parts ...[]byte) string {
		var b []byte
		for _, p := range parts {
			b = binary.BigEndian.AppendUint32(b, uint32(len(p)))
			b = append(b, p...)
		}
		return base64.StdEncoding.EncodeToString(b)
	}
	k32 := make([]byte, 32)
	for name, b := range map[string]string{
		"not base64":          "ssh-ed25519 AAAA",
		"an RSA key":          wire([]byte("ssh-rsa"), []byte{1, 0, 1}, k32),
		"a short key":         wire([]byte("ssh-ed25519"), k32[:31]),
		"bytes after the key": "",
		"a key and a comment": blob + " test@host",
	} {
		if name == "bytes after the key" {
			raw, _ := base64.StdEncoding.DecodeString(wire([]byte("ssh-ed25519"), k32))
			b = base64.StdEncoding.EncodeToString(append(raw, 0))
		}
		if _, err := KeyLine(b); err == nil {
			t.Errorf("%s is accepted", name)
		}
	}
	if _, err := KeyLine(""); !errors.Is(err, ErrNoSupportKey) {
		t.Errorf("no key: %v", err)
	}
}

func TestApplyHeadOnTheStockConfig(t *testing.T) {
	// an AllowUsers line inside the administrators' Match block would override the head for her: it is turned off too
	out, err := ApplyHead([]byte(stockSshdConfig+"       AllowUsers anna\r\n"), "administratoren")
	if err != nil || !strings.Contains(string(out), DisabledPrefix+"       AllowUsers anna\r\n") {
		t.Fatalf("the Match block's AllowUsers line stays on (%v):\n%s", err, out)
	}
	orig := strings.Replace(stockSshdConfig, "Subsystem", "AllowUsers anna\r\nSubsystem", 1)
	got, err := ApplyHead([]byte("\xef\xbb\xbf"+orig), "administratoren")
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	if strings.HasPrefix(s, "\xef\xbb\xbf") || strings.Count(s, "\r\n") != strings.Count(s, "\n") {
		t.Errorf("BOM kept or line endings mixed:\n%q", s)
	}
	lines := strings.Split(strings.TrimSuffix(s, "\r\n"), "\r\n")
	// the head as the design names it (support-gate.md, Machine setup 3; KbdInteractiveAuthentication from P2)
	want := []string{HeadBegin, "AllowUsers jules-support", "PubkeyAuthentication yes", "PasswordAuthentication no",
		"KbdInteractiveAuthentication no", "ChallengeResponseAuthentication no", "DisableForwarding yes", HeadEnd}
	for i, w := range want {
		if lines[i] != w {
			t.Fatalf("line %d %q, want %q", i, lines[i], w)
		}
	}
	at := func(sub string) int {
		for i, l := range lines {
			if strings.Contains(l, sub) {
				return i
			}
		}
		return -1
	}
	if at("Subsystem") > at("Match User") || at("Match User "+SupportUser) > at("Match Group administrators") || at(MatchEnd) > at("Match Group administrators") {
		t.Errorf("order:\n%s", s)
	}
	if at(DisabledPrefix+"AllowUsers anna") < 0 {
		t.Errorf("her AllowUsers line is not turned off:\n%s", s)
	}
	if _, err := ApplyHead(got, "administratoren"); err == nil {
		t.Error("a file with the head is taken as an original")
	}
	if _, err := ApplyHead([]byte(stockSshdConfig), "admins\"\nMatch all"); err == nil {
		t.Error("a group name with a quote and a line break is accepted")
	}
}

func TestApplyHeadWithoutAMatchBlock(t *testing.T) {
	got, err := ApplyHead([]byte("Port 22\nSubsystem sftp sftp-server.exe\n"), "lokale administratoren")
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	if strings.Contains(s, "\r\n") || !strings.HasSuffix(s, "Match Group \"lokale administratoren\"\n       AuthorizedKeysFile __PROGRAMDATA__/ssh/"+AdminKeysFile+"\n"+MatchEnd+"\n") {
		t.Errorf("got:\n%s", s)
	}
	if strings.Index(s, "Subsystem") > strings.Index(s, "Match User") {
		t.Error("the Match block comes before a global line")
	}
}

// The definition of done's read-back on sshd -T output as P2 measured it on VM 250, and its deny cases.
func TestCheckSupportEffective(t *testing.T) {
	good := "port 22\nallowusers jules-support\npubkeyauthentication yes\npasswordauthentication no\n" +
		"kbdinteractiveauthentication no\ndisableforwarding yes\nauthorizedkeysfile __PROGRAMDATA__/ssh/jules_support_authorized_keys\n"
	if err := CheckSupportEffective(ParseEffective(good), "administratoren"); err != nil {
		t.Fatalf("permit: %v", err)
	}
	for name, bad := range map[string]string{
		"keyboard-interactive on":  strings.Replace(good, "kbdinteractiveauthentication no", "kbdinteractiveauthentication yes", 1),
		"forwarding":               strings.Replace(good, "disableforwarding yes", "disableforwarding no", 1),
		"passwords":                strings.Replace(good, "passwordauthentication no", "passwordauthentication yes", 1),
		"the administrators' file": strings.Replace(good, "jules_support_authorized_keys", "administrators_authorized_keys", 1),
		"a second key file":        strings.Replace(good, "jules_support_authorized_keys", "jules_support_authorized_keys .ssh/authorized_keys", 1),
		"another user allowed":     strings.Replace(good, "allowusers jules-support", "allowusers jules-support anna", 1),
		"AllowUsers missing":       strings.Replace(good, "allowusers jules-support\n", "", 1),
		"another port":             strings.Replace(good, "port 22", "port 2222", 1),
		"a second port":            good + "port 2222\n",
		"an address on a port":     good + "listenaddress 0.0.0.0:2222\n",
		"a certificate authority":  good + "trustedusercakeys C:/ca.pub\n",
		"a key command":            good + "authorizedkeyscommand C:/keys.exe\n",
		"a forced command":         good + "forcecommand C:/x.exe\n",
		"jules-support denied":     good + "denyusers jules-support\n",
		"empty passwords":          good + "permitemptypasswords yes\n",
		"groups without his":       good + "allowgroups helpdesk\n",
	} {
		if err := CheckSupportEffective(ParseEffective(bad), "administratoren"); err == nil {
			t.Errorf("%s is accepted", name)
		}
	}
	// what Windows Server 2025 answers with its own settings (read on GitHub's machine), and a German group name
	stock := "listenaddress 0.0.0.0:22\nlistenaddress [::]:22\nhostbasedauthentication no\ngssapiauthentication no\npermitemptypasswords no\n" +
		"forcecommand none\nchrootdirectory none\ntrustedusercakeys none\nauthorizedprincipalsfile none\nauthorizedkeyscommand none\nauthorizedprincipalscommand none\n"
	for _, groups := range []string{"", "allowgroups administrators\nallowgroups openssh users\n", "allowgroups Administratoren\n"} {
		if err := CheckSupportEffective(ParseEffective(good+stock+groups), "administratoren"); err != nil {
			t.Errorf("permit with %q: %v", groups, err)
		}
	}
	her := ParseEffective("allowusers jules-support\npasswordauthentication no\n")
	if err := CheckOwnerRefused(her, "anna"); err != nil {
		t.Fatalf("permit: %v", err)
	}
	for _, out := range []string{"allowusers jules-support\nallowusers anna\n", "passwordauthentication no\n", "allowusers anna\n"} {
		if err := CheckOwnerRefused(ParseEffective(out), "anna"); err == nil {
			t.Errorf("her login is let through by %q", out)
		}
	}
}

func TestGuardTaskXML(t *testing.T) {
	exe := `C:\Program Files\Jules Solutions\jules-installer.exe`
	s, err := GuardTaskXML(exe)
	if err != nil {
		t.Fatal(err)
	}
	var tk task
	if err := xml.Unmarshal([]byte(strings.Replace(s, `encoding="UTF-16"`, `encoding="UTF-8"`, 1)), &tk); err != nil {
		t.Fatalf("%v\n%s", err, s)
	}
	st := tk.Settings
	if st.MultipleInstancesPolicy != "Parallel" || st.ExecutionTimeLimit != "PT1M" || st.DisallowStartIfOnBatteries ||
		st.StopIfGoingOnBatteries || !st.Enabled || !st.StartWhenAvailable {
		t.Errorf("settings %+v", st)
	}
	if tk.Principals.Principal.UserID != "S-1-5-18" || tk.Actions.Exec.Command != exe || tk.Actions.Exec.Arguments != "gate guard" {
		t.Errorf("principal %+v, action %+v", tk.Principals, tk.Actions)
	}
	if tk.Triggers.Time == nil || tk.Triggers.Time.Repetition == nil || tk.Triggers.Time.Repetition.Interval != "PT1M" || tk.Triggers.Boot != nil {
		t.Errorf("triggers %+v", tk.Triggers)
	}
	for _, bad := range []string{`jules-installer.exe`, `C:\x" gate run & calc "`, ""} {
		if _, err := GuardTaskXML(bad); err == nil {
			t.Errorf("program %q is accepted", bad)
		}
	}
}

func TestProfileTaskXML(t *testing.T) {
	ps := `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	sid := "S-1-5-21-1111111111-2222222222-3333333333-1002"
	s, err := ProfileTaskXML(ps, sid)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s, "<BootTrigger>") || !strings.Contains(s, "<ExecutionTimeLimit>PT5M</ExecutionTimeLimit>") {
		t.Errorf("task:\n%s", s)
	}
	script := decodedCommand(t, s)
	if !strings.Contains(script, "SID='"+sid+"'") || !strings.Contains(script, "GetFolder('"+ProfileTaskFolder+"').DeleteTask('"+ProfileTaskName+"', 0)") {
		t.Errorf("script:\n%s", script)
	}
	for _, bad := range []string{"S-1-5-18", "S-1-5-21-1' ; calc ; '", ""} {
		if _, err := ProfileTaskXML(ps, bad); err == nil {
			t.Errorf("SID %q is accepted", bad)
		}
	}
}

// Every text key the setup emits is in the catalog, in both forms of address.
func TestEmittedKeysAreInTheCatalog(t *testing.T) {
	c, err := i18n.Default()
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, st := range SetupSteps {
		keys = append(keys, "engine.support."+st.id+".eingerichtet", "engine.support."+st.id+".vorhanden")
	}
	for _, k := range keys {
		if !c.EngineKeyKnown(i18n.Key(k)) {
			t.Errorf("%s is not in the catalog", k)
		}
	}
	for _, k := range RefusedKeys {
		l := (&Refused{Key: k}).Line()
		if arg := map[string]string{"firewall_regel": "regel", "ssh_einstellung": "zeile", "ssh_programm": "programm"}[k]; arg != "" {
			l.Args = map[string]string{arg: "My SSH"} // the three that name something
		}
		for _, a := range []i18n.Address{i18n.Du, i18n.Sie} {
			if text, err := c.For(a).EngineText(l.ID, i18n.Key(l.TextKey), l.Args); err != nil || strings.Contains(fmt.Sprint(text), "My SSH") != (l.Args != nil) {
				t.Errorf("%s (%s): %q %v", k, a, text, err)
			}
		}
	}
	if c.EngineKeyKnown(i18n.Key("engine.support.nicht_da.eingerichtet")) {
		t.Error("control: an unknown key is known")
	}
}

// A setting of the PC's own that does not go with the support is found in the file, before anything changes.
func TestForeignSetting(t *testing.T) {
	for _, ok := range []string{stockSshdConfig, "", "Port 22\nListenAddress 0.0.0.0\nListenAddress ::\nListenAddress [::]:22\n", "#Port 2222\nTrustedUserCAKeys none\nAllowGroups administrators \"openssh users\"\n"} {
		if got := ForeignSetting([]byte(ok)); got != "" {
			t.Errorf("%q is refused for %q", ok, got)
		}
	}
	for _, bad := range []string{"Port 2222", "port=2222", "Port \"2222\"", "ListenAddress 0.0.0.0:2222", "ListenAddress [::]:2222", "TrustedUserCAKeys C:/ca.pub",
		"  AuthorizedKeysCommand C:/keys.exe", "ForceCommand x", "DenyUsers anna", "ChrootDirectory C:/x"} {
		if got := ForeignSetting([]byte(stockSshdConfig + bad + "\r\n")); got != strings.TrimSpace(bad) {
			t.Errorf("%q: %q", bad, got)
		}
	}
}
