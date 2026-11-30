// Package keystore puts her platform key where everything that needs it reads
// it at run time (design section 4.4): engine step 50 and the launcher read it
// with `op read`, nothing reads it from a file.
//
// The flow talks to a Store, never to 1Password directly. v1 has one Store,
// her 1Password (OnePassword); the OS store (t65) is a second implementation,
// and the flow does not change.
package keystore

import (
	"context"
	"errors"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/secret"
)

// ItemTitle is the item her key is stored as. Engine step 50 looks it up by
// this title (-KeyItem), so it is one constant, never a text of the catalog.
const ItemTitle = "Jules Solutions Platform"

// PollInterval is how often page 5a asks whether the store is ready (flow.md:
// every 3 seconds, then it goes on by itself).
const PollInterval = 3 * time.Second

// Ref names the stored key without holding it: for 1Password the secret
// reference op://<vault id>/<item id>/<field id>, ids only, language-independent
// (the same form engine step 50 writes into the profile).
type Ref string

// ErrMismatch is Check's answer when the store gives back a different value.
var ErrMismatch = errors.New("keystore: the stored key differs from the key in memory")

// Store holds her key.
type Store interface {
	// Ready reports whether the store can take the key now (1Password: an
	// account shows in `op account list`). Not ready is not an error.
	Ready(ctx context.Context) (bool, error)
	// Put stores the key and returns its reference. It never writes the key
	// to a file or an argument, and it leaves exactly one item titled
	// ItemTitle.
	Put(ctx context.Context, key *secret.Secret) (Ref, error)
	// Check reads the stored value back and compares it with key; the value
	// is never returned (flow.md 5a: "op read of the new item answers").
	Check(ctx context.Context, ref Ref, key *secret.Secret) error
}

// WaitReady asks s at once and then every interval until it is ready or ctx
// ends. notReady, if not nil, is told each answer that was not ready (err is
// nil for a plain "not yet"), for the log.
func WaitReady(ctx context.Context, s Store, interval time.Duration, notReady func(err error)) error {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		ok, err := s.Ready(ctx)
		if ok {
			return nil
		}
		if notReady != nil {
			notReady(err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}
