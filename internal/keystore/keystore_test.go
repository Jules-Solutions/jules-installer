package keystore

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Jules-Solutions/jules-installer/internal/proc"
	"github.com/Jules-Solutions/jules-installer/internal/secret"
)

var (
	_ Store = (*OnePassword)(nil)
	_ Store = (*Fake)(nil)
)

const testKey = "dck_live_9f8e7d6c5b4a39281706"

// call is one op invocation the fake saw.
type call struct {
	args  []string
	stdin []byte // the slice op was given, kept to check it was wiped
	out   []byte // the slice op answered, kept to check it was wiped
}

// fakeOp answers like the 1Password CLI, by subcommand.
type fakeOp struct {
	accounts string // op account list answer
	list     string // op item list answer
	create   string // op item create answer (it carries the value, as the real one does)
	read     string // op read answer
	get      string // op item get answer (it carries the value, as the real one does)
	fail     map[string]error
	calls    []*call
}

func (f *fakeOp) Run(_ context.Context, _ string, args []string, stdin []byte) ([]byte, error) {
	c := &call{args: args, stdin: stdin}
	f.calls = append(f.calls, c)
	sub := strings.Join(args[:2], " ")
	if err := f.fail[sub]; err != nil {
		return nil, err
	}
	var out string
	switch sub {
	case "account list":
		out = f.accounts
	case "item list":
		out = f.list
	case "item create":
		out = f.create
	case "item delete":
		out = ""
	case "read --no-newline":
		out = f.read
	case "item get":
		out = f.get
	}
	c.out = []byte(out)
	return c.out, nil
}

func (f *fakeOp) find(sub string) []*call {
	var cs []*call
	for _, c := range f.calls {
		if strings.Join(c.args[:2], " ") == sub {
			cs = append(cs, c)
		}
	}
	return cs
}

const createAnswer = `{"id":"newitem0000000000000000000","title":"Jules Solutions Platform","vault":{"id":"vault00000000000000000000000","name":"Private"},"category":"API_CREDENTIAL","fields":[{"id":"notesPlain","type":"STRING","label":"notesPlain"},{"id":"credential","type":"CONCEALED","label":"credential","value":"` + testKey + `"}]}`

const listWithOld = `[{"id":"olditem0000000000000000000","title":"Jules Solutions Platform","category":"API_CREDENTIAL","vault":{"id":"vault00000000000000000000000"}},
 {"id":"otheritem00000000000000000","title":"Something else","category":"API_CREDENTIAL","vault":{"id":"vault00000000000000000000000"}}]`

func newStore(f *fakeOp) *OnePassword { return &OnePassword{Bin: `C:\op\op.exe`, Run: f} }

// The DoD of t24: the key goes from memory into op item create on stdin, never
// as an argument, and every buffer that held it is wiped.
func TestPutKeyOnStdinOnly(t *testing.T) {
	f := &fakeOp{list: listWithOld, create: createAnswer}
	ref, err := newStore(f).Put(context.Background(), secret.New([]byte(testKey)))
	if err != nil {
		t.Fatal(err)
	}
	if want := Ref("op://vault00000000000000000000000/newitem0000000000000000000/credential"); ref != want {
		t.Errorf("ref = %q, want %q", ref, want)
	}
	for _, c := range f.calls {
		if strings.Contains(strings.Join(c.args, " "), testKey) {
			t.Errorf("the key is on op's arguments: %q", c.args)
		}
	}
	creates := f.find("item create")
	if len(creates) != 1 {
		t.Fatalf("item create calls = %d, want 1", len(creates))
	}
	c := creates[0]
	if got := strings.Join(c.args, " "); got != "item create --tags jules-solutions --format json -" {
		t.Errorf("create args = %q", got)
	}
	// The template op got: the key was its credential value...
	if n := len(c.stdin); n == 0 {
		t.Fatal("op item create got no stdin")
	}
	// ...and both the template and op's answer (which carries the value) are zeroed now.
	if !allZero(c.stdin) {
		t.Errorf("the template on stdin was not wiped: %q", c.stdin)
	}
	if !allZero(c.out) {
		t.Errorf("op's answer was not wiped")
	}
}

// What op receives is the item template the CLI documents: title, category,
// one concealed credential field with the key as its value.
func TestTemplateShape(t *testing.T) {
	tmpl, err := template(secret.New([]byte(testKey)))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"title":"Jules Solutions Platform","category":"API_CREDENTIAL","fields":[{"id":"credential","type":"CONCEALED","label":"credential","value":"` + testKey + `"}]}`
	if string(tmpl) != want {
		t.Errorf("template =\n%s\nwant\n%s", tmpl, want)
	}
	for _, bad := range []string{`dck_"quote`, `dck_back\slash`, "dck_new\nline", "dck_space here"} {
		if _, err := template(secret.New([]byte(bad))); err == nil {
			t.Errorf("template(%q): want refusal", bad)
		}
	}
}

// Re-run: the older item of the same title is archived after the new one is
// stored, so step 50's lookup by title finds exactly one. Other items stay.
func TestPutArchivesOlderItem(t *testing.T) {
	f := &fakeOp{list: listWithOld, create: createAnswer}
	if _, err := newStore(f).Put(context.Background(), secret.New([]byte(testKey))); err != nil {
		t.Fatal(err)
	}
	dels := f.find("item delete")
	if len(dels) != 1 || strings.Join(dels[0].args, " ") != "item delete olditem0000000000000000000 --archive" {
		var got []string
		for _, d := range dels {
			got = append(got, strings.Join(d.args, " "))
		}
		t.Errorf("deletes = %q, want one archive of olditem", got)
	}
	// Order: create before archive, so a failed create never loses the old key.
	var order []string
	for _, c := range f.calls {
		order = append(order, c.args[1])
	}
	if strings.Join(order, ",") != "list,create,delete" {
		t.Errorf("call order = %v", order)
	}
}

func TestPutCreateFailsArchivesNothing(t *testing.T) {
	f := &fakeOp{list: listWithOld, fail: map[string]error{"item create": &proc.ExitError{Program: "op.exe", Err: errors.New("exit status 1"), Stderr: "authorization prompt dismissed"}}}
	if _, err := newStore(f).Put(context.Background(), secret.New([]byte(testKey))); err == nil {
		t.Fatal("want an error")
	}
	if n := len(f.find("item delete")); n != 0 {
		t.Errorf("archived %d items after a failed create", n)
	}
	if c := f.find("item create"); len(c) != 1 || !allZero(c[0].stdin) {
		t.Error("the template was not wiped after a failed create")
	}
}

func TestPutRefusesEmptyKey(t *testing.T) {
	f := &fakeOp{list: "[]", create: createAnswer}
	if _, err := newStore(f).Put(context.Background(), secret.New(nil)); err == nil {
		t.Fatal("want refusal of an empty key")
	}
	if len(f.calls) != 0 {
		t.Errorf("op was called %d times for an empty key", len(f.calls))
	}
}

func TestPutRefusesAnswerWithoutConcealedField(t *testing.T) {
	f := &fakeOp{list: "[]", create: `{"id":"newitem0000000000000000000","vault":{"id":"vault00000000000000000000000"},"fields":[{"id":"username","type":"STRING"}]}`}
	if _, err := newStore(f).Put(context.Background(), secret.New([]byte(testKey))); err == nil || !strings.Contains(err.Error(), "concealed") {
		t.Fatalf("err = %v, want a refusal naming the concealed field", err)
	}
}

func TestCheckReadsBack(t *testing.T) {
	ref := Ref("op://v/i/credential")
	f := &fakeOp{read: testKey + "\n"}
	s := newStore(f)
	if err := s.Check(context.Background(), ref, secret.New([]byte(testKey))); err != nil {
		t.Fatalf("permit: %v", err)
	}
	if got := strings.Join(f.calls[0].args, " "); got != "read --no-newline op://v/i/credential" {
		t.Errorf("read args = %q", got)
	}
	if !allZero(f.calls[0].out) {
		t.Error("op read's answer was not wiped")
	}
	f.read = "dck_some_other_key"
	if err := s.Check(context.Background(), ref, secret.New([]byte(testKey))); !errors.Is(err, ErrMismatch) {
		t.Fatalf("deny: err = %v, want ErrMismatch", err)
	}
}

func TestReady(t *testing.T) {
	for _, tc := range []struct {
		answer string
		want   bool
	}{
		{"", false},
		{"[]", false},
		{`[{"url":"my.1password.eu","email":"anna@example.com","user_uuid":"U","account_uuid":"A"}]`, true},
	} {
		f := &fakeOp{accounts: tc.answer}
		got, err := newStore(f).Ready(context.Background())
		if err != nil || got != tc.want {
			t.Errorf("answer %q: Ready = %v, %v; want %v", tc.answer, got, err, tc.want)
		}
	}
	f := &fakeOp{fail: map[string]error{"account list": errors.New("No accounts configured for use with 1Password CLI")}}
	if ok, err := newStore(f).Ready(context.Background()); ok || err == nil {
		t.Errorf("failing op: Ready = %v, %v; want false and the error", ok, err)
	}
}

// Page 5a polls and goes on by itself once 1Password is ready.
func TestWaitReadyPolls(t *testing.T) {
	fk := &Fake{NotReadyFor: 2}
	var notYet int
	if err := WaitReady(context.Background(), fk, time.Millisecond, func(error) { notYet++ }); err != nil {
		t.Fatal(err)
	}
	if fk.Readies() != 3 || notYet != 2 {
		t.Errorf("readies = %d, not-yet = %d; want 3 and 2", fk.Readies(), notYet)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := WaitReady(ctx, &Fake{NotReadyFor: 1 << 30}, time.Millisecond, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("never ready: err = %v, want the context's deadline", err)
	}
}

func TestFakeRoundTrip(t *testing.T) {
	fk := &Fake{}
	key := secret.New([]byte(testKey))
	ref, err := fk.Put(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	if err := fk.Check(context.Background(), ref, key); err != nil {
		t.Fatal(err)
	}
	if err := fk.Check(context.Background(), ref, secret.New([]byte("dck_x"))); !errors.Is(err, ErrMismatch) {
		t.Errorf("err = %v", err)
	}
}

func allZero(b []byte) bool { return len(bytes.Trim(b, "\x00")) == 0 }
