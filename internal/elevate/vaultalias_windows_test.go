package elevate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/engine"
)

// restless is the real file system on a PC where another program tries, before every step, to move each folder above
// what is written away and to put a link to elsewhere in its place.
type restless struct {
	winAliasFS
	t         *testing.T
	root      string // the folders below it are tried
	elsewhere string
	tries     int
	moved     []string
}

func (r *restless) move(p string) {
	for q := filepath.Dir(p); len(q) > len(r.root); q = filepath.Dir(q) {
		if _, err := os.Lstat(q); err != nil {
			continue
		}
		r.tries++
		if err := os.Rename(q, q+"-away"); err != nil {
			continue
		}
		r.moved = append(r.moved, q)
		if err := r.winAliasFS.MakeJunction(q, r.elsewhere); err != nil {
			r.t.Fatal(err)
		}
		return
	}
}

func (r *restless) Mkdir(p string) error {
	r.move(p)
	return r.winAliasFS.Mkdir(p)
}

func (r *restless) MakeJunction(link, target string) error {
	r.move(link)
	return r.winAliasFS.MakeJunction(link, target)
}

func (r *restless) RemoveDir(p string) error {
	r.move(p)
	return r.winAliasFS.RemoveDir(p)
}

// aliasPC is a profiles folder of its own, with her vault and a folder altname that holds one more.
func aliasPC(t *testing.T) (r *restless, c Context, link, vault string) {
	t.Helper()
	root, err := longPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	users := filepath.Join(root, "Users")
	vault = filepath.Join(users, "anna", "Vault")
	elsewhere := filepath.Join(root, "elsewhere")
	for _, d := range []string{filepath.Join(vault, ".git"), filepath.Join(users, "altname", "a"), elsewhere} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c = Context{UsersRoot: users, ProfileDir: filepath.Dir(vault), Profiles: []string{filepath.Dir(vault)}}
	return &restless{t: t, root: users, elsewhere: elsewhere}, c, filepath.Join(users, "altname", "a", "b", "Vault"), vault
}

// While the step works, no folder above the link can be moved away, neither one that was there nor one it has made; the
// same for the undo. Afterwards everything can be moved again.
func TestVaultAliasHoldsTheFoldersAboveTheLink(t *testing.T) {
	r, c, link, vault := aliasPC(t)
	created := ""
	err := VaultAlias{FS: r}.Run(context.Background(), map[string]string{"link": link, "target": vault}, c, func(l engine.Line) { created = l.Args["created"] })
	if err != nil || len(r.moved) != 0 {
		t.Fatalf("%v; moved away: %v", err, r.moved)
	}
	if r.tries < 4 { // altname and a before b is made, and b with them before the link is
		t.Fatalf("only %d tries: nothing was shown", r.tries)
	}
	if got, err := (winAliasFS{}).JunctionTarget(link); err != nil || !strings.EqualFold(got, vault) {
		t.Fatalf("the link points to %q (%v), want %s", got, err, vault)
	}
	if created != filepath.Dir(link) {
		t.Fatalf("created %q, want %q", created, filepath.Dir(link))
	}

	r.tries = 0
	if err := RemoveVaultAlias(r, link, strings.Split(created, ";")); err != nil || len(r.moved) != 0 {
		t.Fatalf("undo: %v; moved away: %v", err, r.moved)
	}
	if r.tries < 4 {
		t.Fatalf("undo: only %d tries: nothing was shown", r.tries)
	}
	if _, err := os.Lstat(created); !os.IsNotExist(err) {
		t.Errorf("%s is still there (%v)", created, err)
	}
	if e, err := os.ReadDir(r.elsewhere); err != nil || len(e) != 0 {
		t.Errorf("elsewhere holds %v (%v)", e, err)
	}
	a := filepath.Dir(created)
	if err := os.Rename(a, a+"-2"); err != nil {
		t.Errorf("afterwards the folder is still held: %v", err)
	}
}

// A link above the link is refused where it is held, too: it can come after the step looked.
func TestHoldRefusesALink(t *testing.T) {
	r, _, _, vault := aliasPC(t)
	link := filepath.Join(r.root, "link")
	if err := (winAliasFS{}).MakeJunction(link, r.elsewhere); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(r.root, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{link, file, filepath.Join(r.root, "nothing")} {
		if release, err := (winAliasFS{}).Hold(p); err == nil {
			release()
			t.Errorf("%s is held", p)
		}
	}
	release, err := winAliasFS{}.Hold(vault)
	if err != nil {
		t.Fatal(err)
	}
	release()
}
