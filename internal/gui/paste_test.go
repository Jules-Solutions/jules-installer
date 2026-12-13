package gui

import (
	"strings"
	"testing"

	"github.com/Jules-Solutions/jules-installer/internal/i18n"
)

// The paste step tells her that Windows' clipboard history (Win+V) keeps the
// key she copied, which the program cannot empty (#12 review, finding 15).
func TestPasteNamesTheClipboardHistory(t *testing.T) {
	cat := catalog(t)
	for _, a := range []i18n.Address{i18n.Du, i18n.Sie} {
		s := richState(t, a)
		s.SignIn.Step = "paste"
		vm, err := SceneView(cat, s, PageAnmelden)
		if err != nil {
			t.Fatal(err)
		}
		want, err := cat.For(a).T("anmelden.zwischenablage_verlauf", nil)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(flatten(vm), want) {
			t.Errorf("%s: the paste step does not name the clipboard history", a)
		}
	}
}
