package secret

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"testing"
)

const key = "dck_test_0123456789abcdef"

// Every way the key could reach a log line or a file shows "<secret>" or fails.
func TestNeverPrints(t *testing.T) {
	s := New([]byte(key))
	type exported struct{ Key *Secret }
	type unexported struct{ key *Secret }
	outs := []string{
		fmt.Sprint(s), fmt.Sprintf("%v %+v %#v %s %q %x %X %d", s, s, s, s, s, s, s, s),
		fmt.Sprintf("%v %+v", *s, *s),
		fmt.Sprintf("%v %+v %#v", exported{s}, exported{s}, exported{s}),
		fmt.Sprintf("%v %+v", unexported{s}, unexported{s}),
		fmt.Sprint([]*Secret{s}), fmt.Sprint(map[string]*Secret{"k": s}),
	}
	var sb strings.Builder
	l := log.New(&sb, "", 0)
	l.Printf("key=%v", s)
	outs = append(outs, sb.String())
	for _, o := range outs {
		if strings.Contains(o, key) || strings.Contains(o, fmt.Sprintf("%x", key)) {
			t.Errorf("printed the key: %q", o)
		}
	}
	if !strings.Contains(outs[0], redacted) {
		t.Errorf("Sprint = %q, want %q", outs[0], redacted)
	}
	// The permit side: the bytes are still there for the store to use.
	if string(s.Bytes()) != key {
		t.Fatal("Bytes lost the key")
	}
}

func TestNeverMarshals(t *testing.T) {
	s := New([]byte(key))
	for _, v := range []any{s, struct{ Key *Secret }{s}, map[string]*Secret{"k": s}} {
		b, err := json.Marshal(v)
		if err == nil || !errors.Is(err, ErrNotSerialisable) {
			t.Errorf("json.Marshal(%T) = %q, %v; want ErrNotSerialisable", v, b, err)
		}
	}
	if _, err := s.MarshalText(); !errors.Is(err, ErrNotSerialisable) {
		t.Errorf("MarshalText err = %v", err)
	}
}

func TestWipeZeroes(t *testing.T) {
	buf := []byte(key)
	s := New(buf)
	s.Wipe()
	for i, c := range buf {
		if c != 0 {
			t.Fatalf("byte %d not zeroed after Wipe", i)
		}
	}
	if !s.Empty() || s.Len() != 0 || s.Bytes() != nil {
		t.Error("a wiped secret is not empty")
	}
	var nilS *Secret
	nilS.Wipe() // no panic
	if !nilS.Empty() {
		t.Error("nil secret is not empty")
	}
}

func TestEqual(t *testing.T) {
	s := New([]byte(key))
	if !s.Equal([]byte(key)) {
		t.Error("Equal: same bytes not equal")
	}
	for _, other := range [][]byte{[]byte(key + "x"), []byte("dck_other"), nil} {
		if s.Equal(other) {
			t.Errorf("Equal(%q) = true", other)
		}
	}
	if New(nil).Equal(nil) {
		t.Error("two empty keys compare equal")
	}
}
