package support

import (
	"bytes"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strings"
)

// The sshd_config head (support-gate.md, Machine setup 3). sshd takes the first value it finds for a keyword
// (sshd_config(5)), so the global part goes first in the file, and the Match block for jules-support goes right before
// the file's first Match block: in front of "Match Group administrators", whose AuthorizedKeysFile would otherwise win
// for jules-support, who is an administrator. Every directive after a Match line belongs to that Match block, which
// is why the head is not one block: a Match block at the top would capture the original file's global lines, and
// sshd refuses a Subsystem line inside a Match block.
const (
	HeadBegin  = "# >>> Jules Fernwartung (jules-installer). The removal restores the original file."
	HeadEnd    = "# <<< Jules Fernwartung"
	MatchBegin = "# >>> Jules Fernwartung (jules-installer), Match"
	MatchEnd   = "# <<< Jules Fernwartung, Match"
	// DisabledPrefix marks an AllowUsers line of the original file that the head turned off: global AllowUsers lines
	// add up, and one in a Match block overrides the head for the connections it matches, so either kind naming her
	// would let her log in beside jules-support.
	DisabledPrefix = "#jules-fernwartung# "
)

// SupportKeysFile is the key file of jules-support in %ProgramData%\ssh; AdminKeysFile is the administrators' one.
const (
	SupportKeysFile = "jules_support_authorized_keys"
	AdminKeysFile   = "administrators_authorized_keys"
	SshdConfigFile  = "sshd_config"
	// HostKeyFile is the host key setup looks for: only where it is missing does it run ssh-keygen -A.
	HostKeyFile = "ssh_host_ed25519_key"
	// newSuffix ends the name of a file that is being written, until it is renamed into place (writeAtomic).
	newSuffix = ".jules-new"
)

// HeadDirectives are the global lines of the head, in order. KbdInteractiveAuthentication no: P2 found keyboard-
// interactive still offered (ruling 5 on t30b). ChallengeResponseAuthentication no: Windows' OpenSSH 8.x turns
// keyboard-interactive on again while that one is on, its default; from 8.7 it is another name for the same setting.
var HeadDirectives = []string{
	"AllowUsers " + SupportUser,
	"PubkeyAuthentication yes",
	"PasswordAuthentication no",
	"KbdInteractiveAuthentication no",
	"ChallengeResponseAuthentication no",
	"DisableForwarding yes",
}

var (
	// sshd takes "Keyword value" and "Keyword=value" alike.
	matchLine     = regexp.MustCompile(`(?i)^\s*Match[\s=]`)
	allowUserLine = regexp.MustCompile(`(?i)^\s*AllowUsers[\s=]`)
	groupName     = regexp.MustCompile(`^[^\x00-\x1f"#]+$`)
)

// hasHead reports whether a file holds the head, or the part of it before the first Match line.
func hasHead(cfg []byte) bool {
	return bytes.Contains(cfg, []byte(HeadBegin)) || bytes.Contains(cfg, []byte(MatchBegin))
}

// ApplyHead returns the original sshd_config with the head: the global part first, the Match block for jules-support
// before the first Match line (or, in a file without one, at the end together with the administrators' block), and
// every AllowUsers line of the original turned off, in its Match blocks too. adminGroup is the local name of the Administrators group
// (Win32-OpenSSH before 8.6 matches a group only by its local name: "administratoren" on a German Windows). The
// line endings of the original are kept; a UTF-8 byte order mark is dropped (sshd reads UTF-8).
func ApplyHead(orig []byte, adminGroup string) ([]byte, error) {
	if !groupName.MatchString(adminGroup) {
		return nil, fmt.Errorf("the Administrators group's name %q cannot go into sshd_config", adminGroup)
	}
	text := string(bytes.TrimPrefix(orig, []byte("\xef\xbb\xbf")))
	if hasHead(orig) {
		return nil, fmt.Errorf("sshd_config already holds the Jules Fernwartung head: the original is the backup, not this file")
	}
	nl := "\n"
	if strings.Contains(text, "\r\n") {
		nl = "\r\n"
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	first := -1
	for i, l := range lines {
		if matchLine.MatchString(l) {
			first = i
			break
		}
	}
	for i := range lines {
		if allowUserLine.MatchString(lines[i]) {
			lines[i] = DisabledPrefix + lines[i]
		}
	}
	group := adminGroup
	if strings.ContainsAny(group, " \t") {
		group = `"` + group + `"`
	}
	match := []string{MatchBegin, "Match User " + SupportUser,
		"       AuthorizedKeysFile __PROGRAMDATA__/ssh/" + SupportKeysFile}
	var out []string
	out = append(out, HeadBegin)
	out = append(out, HeadDirectives...)
	out = append(out, HeadEnd)
	if first >= 0 {
		out = append(out, lines[:first]...)
		out = append(out, match...)
		out = append(out, MatchEnd)
		out = append(out, lines[first:]...)
	} else {
		out = append(out, lines...)
		out = append(out, match...)
		out = append(out, "Match Group "+group, "       AuthorizedKeysFile __PROGRAMDATA__/ssh/"+AdminKeysFile, MatchEnd)
	}
	return []byte(strings.Join(out, nl) + nl), nil
}

// Effective is sshd's effective configuration for one connection (sshd -T -C user=...): every keyword in lower case
// with its values, in order.
type Effective map[string][]string

// ParseEffective reads the output of sshd -T: one "keyword value..." per line.
func ParseEffective(out string) Effective {
	e := Effective{}
	for _, l := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		k := strings.ToLower(f[0])
		e[k] = append(e[k], strings.Join(f[1:], " "))
	}
	return e
}

// one returns the keyword's value when it has exactly one.
func (e Effective) one(k string) string {
	if v := e[k]; len(v) == 1 {
		return v[0]
	}
	return ""
}

// ConnectionAddrs are the addresses sshd's effective settings are read for: this PC itself, and one of the tailnet's in
// each family (BlockRemote). A Match Address block may hold for the tailnet alone, and 127.0.0.1 would not show it.
var ConnectionAddrs = []string{"127.0.0.1", "100.64.0.1", "fd7a:115c:a1e0::1"}

// CheckSSHUserName refuses a Windows account name that sshd -T cannot be asked about: sshd splits its question at
// commas. Spaces, umlauts and apostrophes are fine, and common in local accounts.
func CheckSSHUserName(name string) error {
	bad := func(r rune) bool { return r < ' ' || r == 0x7f || r == ',' || r == '"' }
	if name == "" || strings.ContainsFunc(name, bad) {
		return fmt.Errorf("the account name %q has a character sshd cannot be asked about (a comma, a quotation mark or a control character)", name)
	}
	return nil
}

// hostKeyFile: a host key as ssh-keygen -A names it, or its public half.
var hostKeyFile = regexp.MustCompile(`^ssh_host_[a-z0-9]+_key(\.pub)?$`)

// sshdMakes: what a first start of sshd leaves in %ProgramData%\ssh beside its sshd_config.
var sshdMakes = regexp.MustCompile(`^(?i:ssh_host_[a-z0-9]+_key(\.pub)?|logs|sshd\.pid)$`)

// keygenWrites: a host key that ssh-keygen -A is still writing, and the key it will be. It ends such a name with ten
// random letters and digits.
var keygenWrites = regexp.MustCompile(`^(?i:(ssh_host_[a-z0-9]+_key)(?:\.pub)?\.[a-z0-9]{10})$`)

// halfWritten reports whether n, a file in %ProgramData%\ssh, is one that setup, the removal or ssh-keygen was still
// writing when the PC went off or the program was ended. A file that was there before setup never is. ssh-keygen ran for
// setup only where HostKeyFile was missing, and it leaves a key alone that is there: a name after such a key is a copy
// she made.
func (before SSHDirState) halfWritten(n string) bool {
	switch {
	case containsFold(before.Names, n):
		return false
	case strings.EqualFold(n, SshdConfigFile+newSuffix), strings.EqualFold(n, SupportKeysFile+newSuffix):
		return true
	}
	key := keygenWrites.FindStringSubmatch(n)
	return key != nil && !containsFold(before.Names, HostKeyFile) && !containsFold(before.Names, key[1])
}

// foreignKeywords are settings of a PC's own sshd_config that do not go with the support: a certificate authority or a
// key command would be a second key to the account, the others would change who gets in or what runs.
var foreignKeywords = []string{"trustedusercakeys", "authorizedkeyscommand", "authorizedprincipalsfile",
	"authorizedprincipalscommand", "forcecommand", "chrootdirectory", "denyusers", "denygroups"}

// ForeignSetting returns the first line of a PC's own sshd_config that does not go with the support: another port, or
// one of foreignKeywords. It reads the file, so a PC can be refused before anything on it changes; what sshd makes of
// the whole, included files among it, is CheckSupportEffective's.
func ForeignSetting(cfg []byte) string {
	for _, l := range strings.Split(strings.ReplaceAll(string(cfg), "\r\n", "\n"), "\n") {
		f := strings.FieldsFunc(l, func(r rune) bool { return r == ' ' || r == '\t' || r == '=' || r == '"' })
		if len(f) < 2 || strings.HasPrefix(f[0], "#") {
			continue
		}
		k, v := strings.ToLower(f[0]), strings.ToLower(f[1])
		switch {
		case k == "port" && v != "22",
			k == "listenaddress" && listenPort(v) != "22",
			slices.Contains(foreignKeywords, k) && v != "none":
			return strings.TrimSpace(l)
		}
	}
	return ""
}

// listenPort is the port of a ListenAddress value ("host", "host:port", "[host]:port", or a bare IPv6 address); 22
// when it names none.
func listenPort(v string) string {
	if _, port, err := net.SplitHostPort(v); err == nil {
		return port
	}
	return "22"
}

// CheckSupportEffective is the read-back of the head for jules-support (the definition of done of t32: sshd -T -C
// user=jules-support shows the ProgramData key file and disableforwarding yes): port 22 alone, only jules-support is
// allowed, keys only, no forwarding, the key file is jules_support_authorized_keys in %ProgramData%\ssh, and nothing
// beside that file opens the account. The block rule, the gate's watch and her banner know port 22 only. adminGroup is
// the local name of the Administrators.
func CheckSupportEffective(e Effective, adminGroup string) error {
	var bad []string
	want := map[string]string{
		"port":                         "22",
		"allowusers":                   SupportUser,
		"pubkeyauthentication":         "yes",
		"passwordauthentication":       "no",
		"kbdinteractiveauthentication": "no",
		"disableforwarding":            "yes",
	}
	for _, k := range sortedKeys(want) {
		if got := strings.ToLower(e.one(k)); got != want[k] {
			bad = append(bad, fmt.Sprintf("%s %q, want %q", k, strings.Join(e[k], " | "), want[k]))
		}
	}
	for _, k := range foreignKeywords {
		if v := strings.Join(e[k], " | "); v != "" && !strings.EqualFold(v, "none") {
			bad = append(bad, fmt.Sprintf("%s %q, want none", k, v))
		}
	}
	for _, k := range []string{"hostbasedauthentication", "gssapiauthentication", "kerberosauthentication", "permitemptypasswords"} {
		if v := strings.Join(e[k], " | "); v != "" && !strings.EqualFold(v, "no") {
			bad = append(bad, fmt.Sprintf("%s %q, want no", k, v))
		}
	}
	for _, a := range e["listenaddress"] { // "ListenAddress 0.0.0.0:2222" is another port, whatever Port says
		if !strings.HasSuffix(a, ":22") {
			bad = append(bad, fmt.Sprintf("listenaddress %q, want port 22", a))
		}
	}
	// AllowGroups narrows AllowUsers further. Windows Server 2025 ships it with the Administrators in it, and he is one.
	if groups := strings.ToLower(strings.Join(e["allowgroups"], " ")); groups != "" &&
		!strings.Contains(groups, "administrators") && !strings.Contains(groups, strings.ToLower(adminGroup)) {
		bad = append(bad, fmt.Sprintf("allowgroups %q leaves the Administrators out", groups))
	}
	akf := e.one("authorizedkeysfile")
	if !strings.HasSuffix(strings.ReplaceAll(strings.ToLower(akf), `\`, "/"), "/ssh/"+SupportKeysFile) || strings.Contains(akf, " ") {
		bad = append(bad, fmt.Sprintf("authorizedkeysfile %q, want %%ProgramData%%/ssh/%s alone", akf, SupportKeysFile))
	}
	if len(bad) > 0 {
		return fmt.Errorf("sshd's effective settings for %s: %s", SupportUser, strings.Join(bad, "; "))
	}
	return nil
}

// CheckOwnerRefused is the read-back that a login as her account is refused: sshd's effective AllowUsers for her
// connection names jules-support alone, so her name is not let in (the definition of done of t32).
func CheckOwnerRefused(e Effective, her string) error {
	allowed := strings.Fields(strings.ToLower(strings.Join(e["allowusers"], " ")))
	if len(allowed) != 1 || allowed[0] != SupportUser {
		return fmt.Errorf("sshd's effective AllowUsers for %s is %q, not %s alone", her, allowed, SupportUser)
	}
	for _, a := range allowed {
		if strings.EqualFold(a, her) {
			return fmt.Errorf("sshd lets %s in", her)
		}
	}
	return nil
}
