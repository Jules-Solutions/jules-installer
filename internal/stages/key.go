package stages

import (
	"context"
	"errors"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
	"github.com/Jules-Solutions/jules-installer/internal/i18n"
	"github.com/Jules-Solutions/jules-installer/internal/keystore"
	"github.com/Jules-Solutions/jules-installer/internal/secret"
)

// KeyStage is page 5a: once her store is ready (1Password: she signed in and
// switched on the CLI integration), her key goes in, is read back, and is
// wiped from memory (design section 4.4).
type KeyStage struct {
	Store  keystore.Store
	Poll   time.Duration          // 0: keystore.PollInterval (3 s)
	Key    func() *secret.Secret  // lends the key (SignIn.Key)
	Forget func()                 // wipes it once stored (SignIn.ForgetKey)
	Stored func(ref keystore.Ref) // optional: where it went (Setup.KeyStored)
	Lost   func()                 // optional: no key in memory, and none in her 1Password (Setup.KeyLost)
	// Find, when set, finds her key's item that an earlier run stored: a resumed run has no key in memory, and 5a is
	// done once it is there (keystore.OnePassword.Find). An empty Ref is no item.
	Find func(ctx context.Context) (keystore.Ref, error)
	Log  Logf
}

// noteKeinSchluessel: a resumed run found no key in her 1Password; she starts the program again and signs in (a
// draft for his read at t52).
const noteKeinSchluessel = i18n.Key("programme.1p_kein_schluessel")

// ErrNoKey: page 5a was reached without a key in memory.
var ErrNoKey = errors.New("stages: no key in memory to store")

// Enter runs page 5a.
func (k *KeyStage) Enter(ctx context.Context, u Updater) error {
	poll := k.Poll
	if poll <= 0 {
		poll = keystore.PollInterval
	}
	u.Update(func(st *gui.State) { st.Programmes.Part, st.Programmes.OnePassword = "1p", "anleitung" })
	u.Phase(gui.PhaseWaiting)
	err := keystore.WaitReady(ctx, k.Store, poll, func(err error) {
		if err != nil {
			k.Log.printf("keystore: not ready yet: %v", err)
		}
	})
	if err != nil {
		return err
	}
	var key *secret.Secret
	if k.Key != nil {
		key = k.Key()
	}
	if key.Empty() {
		return k.stored(ctx, u)
	}
	u.Update(func(st *gui.State) { st.Programmes.OnePassword = "hello" })
	u.Phase(gui.PhaseRunning)
	ref, err := k.Store.Put(ctx, key)
	if err != nil {
		return err // the key stays in memory: "Nochmals versuchen" tries again
	}
	if err := k.Store.Check(ctx, ref, key); err != nil {
		return err
	}
	k.Log.printf("keystore: her key is stored as %s and read back; wiped from memory", ref)
	if k.Forget != nil {
		k.Forget()
	}
	if k.Stored != nil {
		k.Stored(ref)
	}
	u.Update(func(st *gui.State) { st.Programmes.OnePassword = "fertig" })
	return nil
}

// stored is 5a in a resumed run: no key in memory, so the item an earlier run stored must be there. Without one
// (she deleted it in the meantime), the page fails with ErrNoKey: her key comes only from page 2's sign-in. She starts
// the program again, and because Lost took the sign-in's mark back, that start goes on there.
func (k *KeyStage) stored(ctx context.Context, u Updater) error {
	if k.Find == nil {
		return ErrNoKey
	}
	u.Phase(gui.PhaseRunning)
	ref, err := k.Find(ctx)
	if err != nil {
		return err
	}
	if ref == "" {
		if k.Lost != nil {
			k.Lost()
		}
		u.Update(func(st *gui.State) { st.Notes[gui.PageProgramme] = gui.T(noteKeinSchluessel) })
		return ErrNoKey
	}
	k.Log.printf("keystore: no key in memory; her key is in 1Password as %s from an earlier run", ref)
	if k.Stored != nil {
		k.Stored(ref)
	}
	u.Update(func(st *gui.State) { st.Programmes.OnePassword = "fertig" })
	return nil
}
