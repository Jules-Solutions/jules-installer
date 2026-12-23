//go:build windows

package gate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/Jules-Solutions/jules-installer/internal/winenv"
)

// sshDir is %ProgramData%\ssh, where OpenSSH keeps sshd_config and the key files.
func sshDir() (string, error) {
	pd, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return "", err
	}
	return filepath.Join(pd, "ssh"), nil
}

// Observe reads the current fingerprint (support-gate.md, the tamper
// check). Setup records the expected one with the same reads, so the two
// always compare like with like. Every read that fails fails the whole
// observation: a partial fingerprint would show her drift that is not there.
func (w *winSystem) Observe() (Fingerprint, error) {
	var f Fingerprint
	err := withService(SshdService, func(s *mgr.Service) error {
		c, err := s.Config()
		if err != nil {
			return err
		}
		f.SshdStartType = startTypeName(c.StartType)
		for _, d := range c.Dependencies {
			if strings.EqualFold(d, ServiceName) {
				f.SshdDependsOnGate = true
			}
		}
		return nil
	})
	if err != nil {
		return Fingerprint{}, fmt.Errorf("sshd config: %w", err)
	}
	dir, err := sshDir()
	if err != nil {
		return Fingerprint{}, err
	}
	for _, x := range []struct {
		name string
		dst  *string
	}{
		{"sshd_config", &f.SshdConfigSHA256},
		{"jules_support_authorized_keys", &f.SupportKeysSHA256},
		{"administrators_authorized_keys", &f.AdminKeysSHA256},
	} {
		if *x.dst, err = fileSHA256(filepath.Join(dir, x.name)); err != nil {
			return Fingerprint{}, err
		}
	}
	if f.AdminMembers, err = adminMembers(); err != nil {
		return Fingerprint{}, fmt.Errorf("Administrators: %w", err)
	}
	rule, err := w.ruleState()
	if err != nil {
		return Fingerprint{}, fmt.Errorf("firewall: %w", err)
	}
	f.BlockEnabled, f.RuleShape, f.RuleRemote, f.OtherPort22Rules = rule.Enabled, rule.Shape, rule.Remote, rule.Others
	if f.EventChannelEnabled, err = channelEnabled(); err != nil {
		return Fingerprint{}, fmt.Errorf("event channel: %w", err)
	}
	if f.DefaultShell, err = defaultShell(); err != nil {
		return Fingerprint{}, fmt.Errorf("DefaultShell: %w", err)
	}
	if f.GuardTaskSHA256, err = guardTaskSHA256(); err != nil {
		return Fingerprint{}, fmt.Errorf("guard task: %w", err)
	}
	if f.GateBinarySHA256, err = fileSHA256(w.exe); err != nil {
		return Fingerprint{}, err
	}
	return f.Normalized(), nil
}

func startTypeName(t uint32) string {
	switch t {
	case mgr.StartManual:
		return "manual"
	case mgr.StartAutomatic:
		return "automatic"
	case mgr.StartDisabled:
		return "disabled"
	default:
		return fmt.Sprintf("other-%d", t)
	}
}

// fileSHA256 hashes a file; a missing file hashes to "".
func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ruleReading is what the firewall read returns.
type ruleReading struct {
	Enabled bool     `json:"enabled"`
	Shape   string   `json:"shape"`
	Remote  []string `json:"remote"`
	Others  []string `json:"others"`
}

// ruleScript reads the rule by its Name, whether a stand-in is left, and
// every other enabled inbound allow rule for TCP 22, as JSON (locale-proof).
// Its output is parsed by parseRuleReading.
const ruleScript = `$ErrorActionPreference = 'Stop'
$r = Get-NetFirewallRule -Name '%s'
` + ruleFiltersPS + `
` + standInPS + `
$o = @(Get-NetFirewallPortFilter -Protocol TCP | Where-Object { @($_.LocalPort) -contains '22' } | Get-NetFirewallRule |
  Where-Object { $_.Enabled -eq 'True' -and $_.Direction -eq 'Inbound' -and $_.Action -eq 'Allow' -and $_.Name -ne '%s' } |
  ForEach-Object { $_.Name })
[pscustomobject]@{ enabled = ([string]$r.Enabled -eq 'True'); shape = ` + ruleShapePS + `; remote = @($a.RemoteAddress); others = $o; standin = $left } | ConvertTo-Json -Compress`

// standInPS looks for a stand-in. The wildcard is what makes the look honest:
// a Name without one is an error when no rule has it, and hiding that error
// would hide a firewall that cannot be read as well. A rule whose Name only
// begins like the stand-in's is not ours.
const standInPS = `$left = [bool]@(Get-NetFirewallRule -Name '` + BlockRuleStandInName + `*' | Where-Object { $_.Name -eq '` + BlockRuleStandInName + `' })`

// ruleFiltersPS reads the filters of the rule in $r, and ruleShapePS renders
// its shape from them (BlockRuleShape). The tamper check, Repair's read-back
// and setup's reading (RuleReadScript) use the same two, so they compare like
// with like.
const ruleFiltersPS = `$a = $r | Get-NetFirewallAddressFilter
$p = $r | Get-NetFirewallPortFilter
$app = $r | Get-NetFirewallApplicationFilter
$svc = $r | Get-NetFirewallServiceFilter
$ift = $r | Get-NetFirewallInterfaceTypeFilter
$if = $r | Get-NetFirewallInterfaceFilter
$sec = $r | Get-NetFirewallSecurityFilter`

const ruleShapePS = `('{0} {1} {2} {3} rport={4} profile={5} program={6} package={7} service={8} iftype={9} if={10} local={11} luser={12} ruser={13} rmachine={14} auth={15} enc={16} platform={17} owner={18} edge={19} dyn={20} appid={21} pfn={22} keywords={23}' -f ` +
	`$r.Direction, $r.Action, $p.Protocol, (@($p.LocalPort) -join ','), (@($p.RemotePort) -join ','), $r.Profile, $app.Program, $app.Package, $svc.Service, $ift.InterfaceType, (@($if.InterfaceAlias) -join ','), (@($a.LocalAddress) -join ','), ` +
	`$sec.LocalUser, $sec.RemoteUser, $sec.RemoteMachine, $sec.Authentication, $sec.Encryption, (@($r.Platform) -join ','), $r.Owner, $r.EdgeTraversalPolicy, ` +
	`$p.DynamicTarget, $r.PolicyAppId, $r.PackageFamilyName, (@($r.RemoteDynamicKeywordAddresses) -join ','))`

func (w *winSystem) ruleState() (ruleReading, error) {
	out, err := w.ps(psObserveTimeout, fmt.Sprintf(ruleScript, BlockRuleName, BlockRuleName))
	if err != nil {
		return ruleReading{}, err
	}
	return parseRuleReading(out)
}

// parseRuleReading reads ruleScript's JSON. PowerShell 5.1 writes a
// one-element array as a bare value, so each list may be a string or a list.
func parseRuleReading(s string) (ruleReading, error) {
	var raw struct {
		Enabled bool            `json:"enabled"`
		Shape   string          `json:"shape"`
		Remote  json.RawMessage `json:"remote"`
		Others  json.RawMessage `json:"others"`
		StandIn bool            `json:"standin"`
	}
	if err := json.Unmarshal([]byte(s), &raw); err != nil {
		return ruleReading{}, fmt.Errorf("rule reading %q: %w", s, err)
	}
	remote, err := remoteList(raw.Remote)
	if err != nil {
		return ruleReading{}, err
	}
	others, err := stringOrList(raw.Others)
	if err != nil {
		return ruleReading{}, err
	}
	if raw.StandIn {
		raw.Shape += StandInLeft
	}
	return ruleReading{Enabled: raw.Enabled, Shape: raw.Shape, Remote: remote, Others: others}, nil
}

// remoteList reads a rule's remote addresses in the spelling the gate writes.
// Windows answers an IPv4 network with its mask, "100.64.0.0/255.192.0.0" for
// the "100.64.0.0/10" it was given. Unchanged, a rule as setup made it would
// drift from setup's own list, and Repair would refuse the recorded baseline
// (ValidAddressSpec).
func remoteList(b json.RawMessage) ([]string, error) {
	list, err := stringOrList(b)
	for i, s := range list {
		list[i] = maskToPrefix(s)
	}
	return list, err
}

// maskToPrefix writes an IPv4 network "a.b.c.d/m.m.m.m" with its prefix
// length; anything else stays as it is.
func maskToPrefix(s string) string {
	addr, mask, ok := strings.Cut(s, "/")
	ip, m := net.ParseIP(addr).To4(), net.ParseIP(mask).To4()
	if !ok || ip == nil || m == nil {
		return s
	}
	ones, bits := net.IPMask(m).Size()
	if bits == 0 { // no prefix: 255.0.255.0
		return s
	}
	return fmt.Sprintf("%s/%d", ip, ones)
}

func stringOrList(b json.RawMessage) ([]string, error) {
	if len(b) == 0 || string(b) == "null" {
		return nil, nil
	}
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		return []string{one}, nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return nil, fmt.Errorf("list %s: %w", b, err)
	}
	return many, nil
}

// defaultShell reads HKLM\SOFTWARE\OpenSSH DefaultShell ("" when unset).
func defaultShell() (string, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\OpenSSH`, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer k.Close()
	v, _, err := k.GetStringValue("DefaultShell")
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	return v, err
}

// guardTaskSHA256 hashes the guard task's XML as the task scheduler exports
// it ("" when the task is missing).
func guardTaskSHA256() (string, error) {
	sys32, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), psEffectTimeout)
	defer cancel()
	cmd, done, err := winenv.Command(ctx, filepath.Join(sys32, "schtasks.exe"), "/query", "/tn", GuardTaskPath, "/xml")
	if err != nil {
		return "", err
	}
	defer done()
	cmd.WaitDelay = psWaitDelay
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", fmt.Errorf("schtasks: %w after %s", ErrTimeout, psEffectTimeout)
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return "", nil // no such task
		}
		return "", err
	}
	sum := sha256.Sum256(out)
	return hex.EncodeToString(sum[:]), nil
}

// netapi32's local group functions are not wrapped by golang.org/x/sys.
var (
	modnetapi32                 = windows.NewLazySystemDLL("netapi32.dll")
	procNetLocalGroupGetMembers = modnetapi32.NewProc("NetLocalGroupGetMembers")
)

// adminMembers lists the SIDs in the local Administrators group, found by
// its well-known SID (its name is translated: "Administratoren").
func adminMembers() ([]string, error) {
	sid, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return nil, err
	}
	name, _, _, err := sid.LookupAccount("")
	if err != nil {
		return nil, err
	}
	group, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	var buf *windowsSIDEntry
	var read, total uint32
	r, _, _ := procNetLocalGroupGetMembers.Call(0, uintptr(unsafe.Pointer(group)), 0,
		uintptr(unsafe.Pointer(&buf)), 0xFFFFFFFF, uintptr(unsafe.Pointer(&read)), uintptr(unsafe.Pointer(&total)), 0)
	if r != 0 {
		return nil, fmt.Errorf("NetLocalGroupGetMembers: %w", windows.Errno(r))
	}
	if buf == nil {
		return nil, nil
	}
	defer windows.NetApiBufferFree((*byte)(unsafe.Pointer(buf)))
	entries := unsafe.Slice(buf, read)
	out := make([]string, 0, read)
	for _, e := range entries {
		out = append(out, e.Sid.String())
	}
	sort.Strings(out)
	return out, nil
}

// windowsSIDEntry is LOCALGROUP_MEMBERS_INFO_0: one PSID.
type windowsSIDEntry struct {
	Sid *windows.SID
}

// Repair restores what can be restored safely to want: sshd's start type
// and its dependency on the gate, the block rule (its state, its shape and
// its remote addresses), DefaultShell, and sshd_config and the key files
// from setup's copies in the gate's baseline folder. It does not change
// another rule for port 22 (contracts §6), remove members of Administrators
// (that could lock out her IT), re-create the guard task or replace its own
// binary; those stay findings until Jules or setup acts. It reports what it
// could not restore.
func (w *winSystem) Repair(want Fingerprint) error {
	return runRepairs(w.repairSteps(), want)
}

// repairStep is one part of Repair, under the name its error carries.
type repairStep struct {
	name string
	run  func(want Fingerprint) error
}

func (w *winSystem) repairSteps() []repairStep {
	return []repairStep{
		{"sshd config", func(Fingerprint) error { return repairSshdService() }},
		{"firewall", w.repairRule},
		{"DefaultShell", func(want Fingerprint) error { return repairDefaultShell(want.DefaultShell) }},
		{"baseline", restoreFromBaseline},
	}
}

// runRepairs runs every step, whatever the ones before it returned.
func runRepairs(steps []repairStep, want Fingerprint) error {
	var errs []error
	for _, s := range steps {
		if err := s.run(want); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", s.name, err))
		}
	}
	return errors.Join(errs...)
}

// repairSshdService restores sshd's start type and its dependency on the gate.
func repairSshdService() error {
	return withService(SshdService, func(s *mgr.Service) error {
		c, err := s.Config()
		if err != nil {
			return err
		}
		c.StartType = mgr.StartManual
		deps := []string{ServiceName}
		for _, d := range c.Dependencies {
			if !strings.EqualFold(d, ServiceName) {
				deps = append(deps, d)
			}
		}
		c.Dependencies = deps
		return s.UpdateConfig(c)
	})
}

func (w *winSystem) repairRule(want Fingerprint) error {
	script, err := repairRuleScript(want)
	if err != nil {
		return err
	}
	_, err = w.ps(psObserveTimeout, script)
	return err
}

// repairRuleScript restores the block rule in place (r2 review finding 10,
// r3 finding 4). One Set-NetFirewallRule call writes the shape, so the
// rule loses every filter that could neuter it and keeps only setup's
// addresses, and there is no moment without a block rule: a call that fails
// leaves the rule that stood. Only a missing rule is created. Then the shape
// is read back; anything but BlockRuleShape is an error.
//
// What Windows 11, Server 2025 and Server 2022 were seen to do shapes the
// text. A rule with a dynamic target or a mapping flag refuses TCP 22 unless
// the same call takes these off. Not every Windows has PackageFamilyName and
// RemoteDynamicKeywordAddresses, and a parameter it does not have fails the
// whole call, so each gets a call of its own, and only when the rule carries
// it.
//
// A policy app id does not come off: Windows keeps it as a condition in the
// rule's LocalUser, "Exists POLICYAPPID://", through every Set, and some of
// these stalled the whole machine. Such a rule blocks nothing for sshd, so it
// is never written to: a stand-in goes up first, then the rule is removed and
// made anew, and the stand-in goes last, once the new rule has read back. One
// that an interrupted repair left goes too, and is never used again: it may be
// disabled, or changed since. Whether one is there is read before anything
// changes, and a look or a removal that fails is the repair's error.
//
// It changes no other rule (contracts §6, 8b807f8): another enabled allow
// rule for TCP 22, such as OpenSSH-Server-In-TCP, is the tamper check's to
// read and show, never Repair's to change. Tailscale-In is nobody's.
func repairRuleScript(want Fingerprint) (string, error) {
	if len(want.RuleRemote) == 0 {
		return "", errors.New("the setup fingerprint names no remote addresses")
	}
	for _, a := range want.RuleRemote {
		if !ValidAddressSpec(a) {
			return "", fmt.Errorf("remote address %q is not an address, a range or a CIDR: refused", a)
		}
	}
	remote := "'" + strings.Join(want.RuleRemote, "','") + "'"
	enabled := "False"
	if want.BlockEnabled {
		enabled = "True"
	}
	return fmt.Sprintf(`$ErrorActionPreference = 'Stop'
`+standInPS+`
$old = Get-NetFirewallRule -Name '%[1]s' -ErrorAction SilentlyContinue
$tagged = $old -and ($old.PolicyAppId -or ($old | Get-NetFirewallSecurityFilter).LocalUser -like '*POLICYAPPID:*')
if ($old -and -not $tagged) {
  Set-NetFirewallRule -Name '%[1]s' -NewDisplayName '%[2]s' -Direction Inbound -Action Block -Protocol TCP -LocalPort 22 -RemotePort Any -RemoteAddress @(%[3]s) -LocalAddress Any -Profile Any -Program Any -Package '' -Service Any -InterfaceAlias Any -InterfaceType Any -LocalUser Any -RemoteUser Any -RemoteMachine Any -Authentication NotRequired -Encryption NotRequired -Platform @() -Owner '' -EdgeTraversalPolicy Block -DynamicTarget Any -LocalOnlyMapping $false -LooseSourceMapping $false -Enabled %[4]s
  if ($old.PackageFamilyName) { Set-NetFirewallRule -Name '%[1]s' -PackageFamilyName '' }
  if ($old.RemoteDynamicKeywordAddresses) { Set-NetFirewallRule -Name '%[1]s' -RemoteDynamicKeywordAddresses @() }
} else {
  if ($tagged) {
    if ($left) { Remove-NetFirewallRule -Name '%[6]s' }
    New-NetFirewallRule -Name '%[6]s' -DisplayName '%[2]s' -Direction Inbound -Action Block -Protocol TCP -LocalPort 22 -RemoteAddress @(%[3]s) -Profile Any -Enabled %[4]s | Out-Null
    Remove-NetFirewallRule -Name '%[1]s'
  }
  New-NetFirewallRule -Name '%[1]s' -DisplayName '%[2]s' -Direction Inbound -Action Block -Protocol TCP -LocalPort 22 -RemoteAddress @(%[3]s) -Profile Any -Enabled %[4]s | Out-Null
}
$r = Get-NetFirewallRule -Name '%[1]s'
`+ruleFiltersPS+`
$shape = `+ruleShapePS+`
if ($shape -ne '%[5]s') { throw "the block rule reads back as: $shape" }
if ($left -or $tagged) { Remove-NetFirewallRule -Name '%[6]s' }`,
		BlockRuleName, BlockRuleDisplayName, remote, enabled, BlockRuleShape, BlockRuleStandInName), nil
}

func repairDefaultShell(want string) error {
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, `SOFTWARE\OpenSSH`, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if want == "" {
		err := k.DeleteValue("DefaultShell")
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	return k.SetStringValue("DefaultShell", want)
}

// restoreFromBaseline copies sshd_config and the key files back from the
// copies setup keeps in the gate's folder (baseline\), each only when the
// copy's hash is the expected one.
func restoreFromBaseline(want Fingerprint) error {
	gdir, err := Dir()
	if err != nil {
		return err
	}
	sdir, err := sshDir()
	if err != nil {
		return err
	}
	var errs []error
	for _, x := range []struct{ name, sum string }{
		{"sshd_config", want.SshdConfigSHA256},
		{"jules_support_authorized_keys", want.SupportKeysSHA256},
		{"administrators_authorized_keys", want.AdminKeysSHA256},
	} {
		dst := filepath.Join(sdir, x.name)
		if cur, err := fileSHA256(dst); err == nil && cur == x.sum {
			continue
		}
		if x.sum == "" {
			// Expected absent: move it aside into the baseline folder, never delete.
			found := x.name + ".found-" + time.Now().UTC().Format("20060102T150405.000000000Z")
			if err := os.Rename(dst, filepath.Join(gdir, "baseline", found)); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", x.name, err))
			}
			continue
		}
		src := filepath.Join(gdir, "baseline", x.name)
		if sum, err := fileSHA256(src); err != nil || sum != x.sum {
			errs = append(errs, fmt.Errorf("%s: no setup copy with the expected hash", x.name))
			continue
		}
		b, err := os.ReadFile(src)
		if err == nil {
			err = os.WriteFile(dst, b, 0o600)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", x.name, err))
		}
	}
	return errors.Join(errs...)
}
