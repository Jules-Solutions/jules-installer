package keystore

import (
	"bytes"
	"context"
	"errors"
	"sync"

	"github.com/Jules-Solutions/jules-installer/internal/secret"
)

// Fake is an in-memory Store for the controller's tests and the preview. It
// keeps a copy of the key (a test fake only; the real stores keep nothing).
type Fake struct {
	mu sync.Mutex
	// NotReadyFor is how many Ready calls answer "not yet" before ready.
	NotReadyFor int
	// PutErr, if set, is Put's answer.
	PutErr error

	readies int
	stored  []byte
	puts    int
}

// Ready implements Store.
func (f *Fake) Ready(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readies++
	return f.readies > f.NotReadyFor, nil
}

// Put implements Store.
func (f *Fake) Put(_ context.Context, key *secret.Secret) (Ref, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.PutErr != nil {
		return "", f.PutErr
	}
	if key.Empty() {
		return "", errors.New("keystore: no key to store")
	}
	f.stored = bytes.Clone(key.Bytes())
	f.puts++
	return Ref("fake://" + ItemTitle), nil
}

// Check implements Store.
func (f *Fake) Check(_ context.Context, _ Ref, key *secret.Secret) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !key.Equal(f.stored) {
		return ErrMismatch
	}
	return nil
}

// Puts is how many times Put stored a key.
func (f *Fake) Puts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.puts
}

// Readies is how many times Ready was asked.
func (f *Fake) Readies() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.readies
}
