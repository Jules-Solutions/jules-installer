package elevate

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/Jules-Solutions/jules-installer/internal/engine"
)

// VaultAliasStep is the plan's step id for the vault alias (contracts.md section 1, revision 4.2).
const VaultAliasStep = "vault-alias"

// VaultAlias makes the absolute path her vault's files were written against resolve on this PC: a directory junction
// at link that points to target, her clone. The allow-list: link lies under the profiles folder (C:\Users) but in no
// user's profile folder and not in Public or Default; target lies inside her own profile folder; neither contains
// the other. At run time target must be an existing folder (not a reparse point) holding a git repository, and an
// existing link is accepted only when it already is this junction. "Rückgängig machen" removes the junction and the
// folders this step created for it (RemoveVaultAlias); the change line carries both.
type VaultAlias struct {
	FS AliasFS // nil: the real file system (Windows only)
}

// AliasFS is the file system the vault alias needs; the Windows one is real, tests use a fake.
type AliasFS interface {
	// Stat reports whether p exists, is a folder and is a reparse point (not following it).
	Stat(p string) (exists, isDir, isReparse bool, err error)
	// JunctionTarget reads the folder a junction points to.
	JunctionTarget(p string) (string, error)
	Mkdir(p string) error
	MakeJunction(link, target string) error
	// RemoveDir removes an empty folder or a junction (never what a junction points to).
	RemoveDir(p string) error
}

var reservedProfileFolders = []string{"Public", "Default", "Default User", "All Users"}

func (VaultAlias) Step() string { return VaultAliasStep }

// Validate is the allow-list; it reads nothing from the disk.
func (VaultAlias) Validate(args map[string]string, c Context) error {
	for _, k := range sortedKeys(args) {
		if k != "link" && k != "target" {
			return &Refusal{Arg: k, Reason: "not an argument of the vault alias"}
		}
	}
	_, _, err := aliasPaths(args, c)
	return err
}

func aliasPaths(args map[string]string, c Context) (link, target string, err error) {
	if _, ok := args["link"]; !ok {
		return "", "", &Refusal{Arg: "link", Reason: "missing"}
	}
	if _, ok := args["target"]; !ok {
		return "", "", &Refusal{Arg: "target", Reason: "missing"}
	}
	if link, err = cleanWinPath(args["link"]); err != nil {
		return "", "", &Refusal{Arg: "link", Reason: err.Error()}
	}
	if target, err = cleanWinPath(args["target"]); err != nil {
		return "", "", &Refusal{Arg: "target", Reason: err.Error()}
	}
	users, err := cleanWinPath(c.UsersRoot)
	if err != nil {
		return "", "", &Refusal{Arg: "link", Reason: "the profiles folder is unknown: " + err.Error()}
	}
	profile, err := cleanWinPath(c.ProfileDir)
	if err != nil {
		return "", "", &Refusal{Arg: "target", Reason: "her profile folder is unknown: " + err.Error()}
	}
	if !strictlyUnder(users, link) {
		return "", "", &Refusal{Arg: "link", Reason: fmt.Sprintf("%s is not under %s", link, users)}
	}
	top := firstBelow(users, link)
	for _, r := range reservedProfileFolders {
		if samePath(top, users+`\`+r) {
			return "", "", &Refusal{Arg: "link", Reason: fmt.Sprintf("%s lies in %s", link, top)}
		}
	}
	for _, p := range c.Profiles {
		cp, err := cleanWinPath(p)
		if err != nil {
			continue
		}
		if samePath(top, cp) || samePath(link, cp) || strictlyUnder(cp, link) || strictlyUnder(link, cp) {
			return "", "", &Refusal{Arg: "link", Reason: fmt.Sprintf("%s lies in a user's profile folder (%s)", link, cp)}
		}
	}
	if !strictlyUnder(profile, target) {
		return "", "", &Refusal{Arg: "target", Reason: fmt.Sprintf("%s is not inside her profile folder %s", target, profile)}
	}
	if samePath(link, target) || strictlyUnder(link, target) || strictlyUnder(target, link) {
		return "", "", &Refusal{Arg: "link", Reason: "link and target contain each other"}
	}
	return link, target, nil
}

// Run creates the junction, and the folders above it that do not exist yet.
func (v VaultAlias) Run(_ context.Context, args map[string]string, c Context, emit func(engine.Line)) error {
	fs := v.FS
	if fs == nil {
		fs = systemAliasFS()
	}
	link, target, err := aliasPaths(args, c)
	if err != nil {
		return err
	}
	ok, isDir, isReparse, err := fs.Stat(target)
	switch {
	case err != nil:
		return err
	case !ok || !isDir:
		return fmt.Errorf("the vault %s is not a folder", target)
	case isReparse:
		return fmt.Errorf("the vault %s is itself a link", target)
	}
	if ok, _, _, err := fs.Stat(target + `\.git`); err != nil || !ok {
		return fmt.Errorf("the vault %s holds no git repository", target)
	}
	exists, _, isReparse, err := fs.Stat(link)
	if err != nil {
		return err
	}
	if exists {
		if !isReparse {
			return fmt.Errorf("%s exists and is not a link", link)
		}
		got, err := fs.JunctionTarget(link)
		if err != nil {
			return err
		}
		if g, err := cleanWinPath(got); err != nil || !samePath(g, target) {
			return fmt.Errorf("%s exists and points elsewhere (%s)", link, got)
		}
		emit(engine.Line{V: 1, Step: VaultAliasStep, Kind: "check", ID: VaultAliasStep, TextKey: "engine.vault_alias.vorhanden",
			Args: map[string]string{"link": link, "target": target}})
		return nil
	}
	// the folders between the profiles folder and the link that do not exist yet, outermost first
	users, _ := cleanWinPath(c.UsersRoot)
	var created []string
	for p := parentWin(link); strictlyUnder(users, p); p = parentWin(p) {
		ok, isDir, isReparse, err := fs.Stat(p)
		if err != nil {
			return err
		}
		if ok {
			if !isDir || isReparse {
				return fmt.Errorf("%s is in the way of the link", p)
			}
			break
		}
		created = append(created, p)
	}
	sort.Slice(created, func(i, j int) bool { return len(created[i]) < len(created[j]) })
	for _, p := range created {
		if err := fs.Mkdir(p); err != nil {
			return err
		}
	}
	if err := fs.MakeJunction(link, target); err != nil {
		return err
	}
	emit(engine.Line{V: 1, Step: VaultAliasStep, Kind: "change", ID: VaultAliasStep, TextKey: "engine.vault_alias.eingerichtet",
		Args: map[string]string{"link": link, "target": target, "created": strings.Join(created, ";")},
		Undo: VaultAliasStep + " remove"})
	return nil
}

// RemoveVaultAlias undoes Run: the junction at link (only if it is one), then the folders it created, innermost
// first, each only if it is empty.
func RemoveVaultAlias(fs AliasFS, link string, created []string) error {
	if fs == nil {
		fs = systemAliasFS()
	}
	l, err := cleanWinPath(link)
	if err != nil {
		return err
	}
	exists, _, isReparse, err := fs.Stat(l)
	if err != nil {
		return err
	}
	if exists {
		if !isReparse {
			return fmt.Errorf("%s is not a link; it stays", l)
		}
		if err := fs.RemoveDir(l); err != nil {
			return err
		}
	}
	sorted := append([]string(nil), created...)
	sort.Slice(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })
	for _, p := range sorted {
		cp, err := cleanWinPath(p)
		if err != nil || !strictlyUnder(cp, l) {
			continue // only folders above the link, as Run recorded them
		}
		if err := fs.RemoveDir(cp); err != nil {
			return err
		}
	}
	return nil
}

func parentWin(p string) string {
	i := strings.LastIndexByte(p, '\\')
	if i <= 2 {
		return p[:3]
	}
	return p[:i]
}
