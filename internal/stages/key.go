package stages

import (
	"context"
	"errors"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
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
	Stored func(ref keystore.Ref) // optional: where it went, for the state record
	Log    Logf
}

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
	key := k.Key()
	if key.Empty() {
		return ErrNoKey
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
