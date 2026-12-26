package elevate

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/Jules-Solutions/jules-installer/internal/engine"
	"github.com/Jules-Solutions/jules-installer/internal/winenv/winenvtest"
)

// ordinary is this process's account without its administrator's rights: what a program she starts has.
func ordinary(t *testing.T) windows.Token {
	t.Helper()
	winenvtest.Elevated(t)
	var own, limited, forThread windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY, &own); err != nil {
		t.Fatal(err)
	}
	defer own.Close()
	admins, err := windows.StringToSid(sidAdministrators)
	if err != nil {
		t.Fatal(err)
	}
	without := windows.SIDAndAttributes{Sid: admins}
	const disableMaxPrivilege = 1
	if ok, _, err := windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken").Call(uintptr(own), disableMaxPrivilege,
		1, uintptr(unsafe.Pointer(&without)), 0, 0, 0, 0, uintptr(unsafe.Pointer(&limited))); ok == 0 {
		t.Fatal(err)
	}
	defer limited.Close()
	if err := windows.DuplicateTokenEx(limited, windows.TOKEN_IMPERSONATE|windows.TOKEN_QUERY, nil, windows.SecurityImpersonation, windows.TokenImpersonation, &forThread); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { forThread.Close() })
	return forThread
}

// as runs f with the rights of tok.
func as(t *testing.T, tok windows.Token, f func()) {
	t.Helper()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.SetThreadToken(nil, tok); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := windows.RevertToSelf(); err != nil {
			panic(err) // this thread must do no more
		}
	}()
	f()
}

const shareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

// busy is the real file system on a PC where an ordinary program tries, before every step, to change the folders above
// what is written.
type busy struct {
	winAliasFS
	t         *testing.T
	program   windows.Token
	root      string // it and the folders below it are tried
	elsewhere string
	tries     int
	done      []string
}

func (b *busy) try(p string) {
	as(b.t, b.program, func() {
		for q := filepath.Dir(p); len(q) >= len(b.root); q = filepath.Dir(q) {
			if _, err := os.Lstat(q); err != nil {
				continue
			}
			for what, err := range map[string]error{
				"moved":     os.Rename(q, q+"-away"),
				"a link":    pointTo(q, b.elsewhere, shareAll),
				"more in":   os.Mkdir(filepath.Join(q, "more"), 0o755),
				"rights of": windows.SetNamedSecurityInfo(q, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, nil, nil),
			} {
				b.tries++
				if err == nil {
					b.done = append(b.done, what+" "+q)
				}
			}
		}
	})
}

func (b *busy) Mkdir(p string) error {
	b.try(p)
	return b.winAliasFS.Mkdir(p)
}

func (b *busy) MakeJunction(link, target string) error {
	b.try(link)
	return b.winAliasFS.MakeJunction(link, target)
}

func (b *busy) RemoveDir(p string) error {
	b.try(p)
	return b.winAliasFS.RemoveDir(p)
}

// Rights as C:\Users has them, and the same with an entry more.
const (
	likeUsers = "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)"
	modify    = "0x1301bf"
)

// aliasPC is a profiles folder of its own on the system drive, with her vault and a folder altname that holds one more.
func aliasPC(t *testing.T) (b *busy, c Context, link, vault string) {
	t.Helper()
	program := ordinary(t)
	root, err := os.MkdirTemp(os.Getenv("SystemDrive")+`\`, "jules-alias-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	setRights(t, root, likeUsers)
	users := filepath.Join(root, "Users")
	vault = filepath.Join(users, "anna", "Vault")
	elsewhere := filepath.Join(root, "elsewhere")
	for _, d := range []string{users, filepath.Dir(vault), vault, filepath.Join(vault, ".git"), filepath.Join(users, "altname"), filepath.Join(users, "altname", "a"), elsewhere} {
		if err := (winAliasFS{}).Mkdir(d); err != nil {
			t.Fatal(err)
		}
	}
	setRights(t, filepath.Dir(vault), likeUsers) // rights of its own, as Windows gives a profile: what happens to the folder above does not reach it
	c = Context{UsersRoot: users, ProfileDir: filepath.Dir(vault), Profiles: []string{filepath.Dir(vault)}}
	return &busy{t: t, program: program, root: users, elsewhere: elsewhere}, c, filepath.Join(users, "altname", "a", "b", "Vault"), vault
}

// setRights gives the folder p the owner and the entries of sddl; without a D: everybody may do everything.
func setRights(t *testing.T, p, sddl string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil && strings.Contains(sddl, "D:") {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, owner, nil, dacl, nil); err != nil {
		t.Fatalf("%s: %v", p, err)
	}
}

func everythingIn(t *testing.T, root string) (all []string) {
	t.Helper()
	if err := filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error { all = append(all, p); return err }); err != nil {
		t.Fatal(err)
	}
	return all
}

// While the step works, an ordinary program changes no folder above the link, neither one that was there nor one the
// step has made; the same for the undo. Afterwards nothing is held any more.
func TestVaultAliasBesideAnOrdinaryProgram(t *testing.T) {
	b, c, link, vault := aliasPC(t)
	created := ""
	err := VaultAlias{FS: b}.Run(context.Background(), map[string]string{"link": link, "target": vault}, c, func(l engine.Line) { created = l.Args["created"] })
	if err != nil || len(b.done) != 0 {
		t.Fatalf("%v; the program did: %q", err, b.done)
	}
	if b.tries < 4*7 { // Users, altname and a before b is made, and b with them before the link is
		t.Fatalf("only %d tries: nothing was shown", b.tries)
	}
	if got, err := (winAliasFS{}).JunctionTarget(link); err != nil || !strings.EqualFold(got, vault) {
		t.Fatalf("the link points to %q (%v), want %s", got, err, vault)
	}
	if created != filepath.Dir(link) {
		t.Fatalf("created %q, want %q", created, filepath.Dir(link))
	}

	b.tries = 0
	if err := RemoveVaultAlias(b, link, strings.Split(created, ";")); err != nil || len(b.done) != 0 {
		t.Fatalf("undo: %v; the program did: %q", err, b.done)
	}
	if b.tries < 4*7 {
		t.Fatalf("undo: only %d tries: nothing was shown", b.tries)
	}
	if _, err := os.Lstat(created); !os.IsNotExist(err) {
		t.Errorf("%s is still there (%v)", created, err)
	}
	a := filepath.Dir(created)
	if err := os.Rename(a, a+"-2"); err != nil {
		t.Errorf("afterwards the folder is still held: %v", err)
	}
}

// Only folders that administrators alone may change are used. In any other the step makes nothing.
func TestVaultAliasOnlyInFoldersOfAdministrators(t *testing.T) {
	b, c, link, vault := aliasPC(t)
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	a := filepath.Dir(filepath.Dir(link))
	alias := VaultAlias{FS: b}
	args := map[string]string{"link": link, "target": vault}
	before := everythingIn(t, b.root)
	for _, p := range []string{a, filepath.Dir(a), c.UsersRoot} {
		for name, sddl := range map[string]string{
			"it is hers":                    strings.Replace(likeUsers, "O:BA", "O:"+user.User.Sid.String(), 1),
			"she may change it":             likeUsers + "(A;;" + modify + ";;;" + user.User.Sid.String() + ")",
			"users may change it":           likeUsers + "(A;OICI;" + modify + ";;;BU)",
			"users may make folders in it":  likeUsers + "(A;;0x4;;;BU)",
			"users may change what is made": likeUsers + "(A;OICIIO;GA;;;BU)",
			"everybody, by no entry at all": "O:BA",
		} {
			setRights(t, p, sddl)
			err := alias.Run(context.Background(), args, c, func(engine.Line) {})
			if err == nil || !strings.Contains(err.Error(), p+" ") || !strings.Contains(err.Error(), "nothing is written there") {
				t.Errorf("%s, %s: %v, want a refusal that names it", p, name, err)
			}
			if after := everythingIn(t, b.root); !slices.Equal(after, before) {
				t.Fatalf("%s, %s: before %q, after %q", p, name, before, after)
			}
		}
		setRights(t, p, likeUsers)
	}
	if err := alias.Run(context.Background(), args, c, func(engine.Line) {}); err != nil {
		t.Errorf("with the rights of administrators alone: %v", err)
	}
}

// What the tests above rest on: the ordinary program does change a folder that users may change.
func TestTheOrdinaryProgram(t *testing.T) {
	b, _, link, _ := aliasPC(t)
	a := filepath.Dir(filepath.Dir(link))
	b.try(filepath.Join(a, "x"))
	if len(b.done) != 0 {
		t.Errorf("in folders of the administrators it did %q", b.done)
	}
	setRights(t, a, likeUsers+"(A;OICI;"+modify+";;;BU)")
	b.try(filepath.Join(a, "x"))
	if len(b.done) == 0 {
		t.Error("it changed nothing in a folder that users may change: the other tests show nothing")
	}
}

// The real profiles folder of this PC may be used, her own folder in it may not. What is no folder is refused, too.
// Until its release a folder stays where it is.
func TestHold(t *testing.T) {
	b, _, _, vault := aliasPC(t)
	_, users, err := profiles()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{users, vault} {
		release, err := winAliasFS{}.Hold(p)
		if err != nil {
			t.Errorf("refused: %v", err)
			continue
		}
		release()
	}
	release, err := winAliasFS{}.Hold(b.elsewhere)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(b.elsewhere, b.elsewhere+"-2"); err == nil {
		t.Error("a held folder was moved")
	}
	release()
	if err := os.Rename(b.elsewhere, b.elsewhere+"-2"); err != nil {
		t.Errorf("after its release: %v", err)
	}
	b.elsewhere += "-2"
	link, file := filepath.Join(b.root, "link"), filepath.Join(b.root, "file")
	if err := (winAliasFS{}).MakeJunction(link, b.elsewhere); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	setRights(t, file, likeUsers) // nothing but its being a file speaks against it
	for p, why := range map[string]string{link: "is not a plain folder", file: "is not a plain folder", filepath.Join(b.root, "nothing"): "cannot find the file", os.Getenv("USERPROFILE"): "nothing is written there"} {
		if release, err := (winAliasFS{}).Hold(p); err == nil {
			release()
			t.Errorf("%s is held", p)
		} else if !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v, want %q", p, err, why)
		}
	}
}
