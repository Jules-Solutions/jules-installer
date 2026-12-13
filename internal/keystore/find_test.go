package keystore

import (
	"context"
	"strings"
	"testing"
)

// A resumed run finds the item an earlier run stored: its reference by ids, from op item get's answer, which
// carries the value and is wiped; no item is an empty reference; two items are refused.
func TestFindTheItemOfAnEarlierRun(t *testing.T) {
	get := strings.Replace(createAnswer, "newitem0000000000000000000", "olditem0000000000000000000", 1)
	f := &fakeOp{list: listWithOld, get: get}
	ref, err := newStore(f).Find(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ref != "op://vault00000000000000000000000/olditem0000000000000000000/credential" {
		t.Errorf("ref %q", ref)
	}
	got := f.find("item get")
	if len(got) != 1 || strings.Join(got[0].args, " ") != "item get olditem0000000000000000000 --vault vault00000000000000000000000 --format json" {
		t.Fatalf("op item get calls %+v", got)
	}
	if !allZero(got[0].out) {
		t.Error("op item get's answer, which carries her key, is not wiped")
	}
	if strings.Contains(string(ref), testKey) {
		t.Error("the reference carries the value")
	}
	none, err := newStore(&fakeOp{list: `[]`}).Find(context.Background())
	if err != nil || none != "" {
		t.Errorf("no item: %q, %v", none, err)
	}
	two := `[{"id":"a0000000000000000000000000","title":"Jules Solutions Platform","category":"API_CREDENTIAL","vault":{"id":"v"}},` +
		`{"id":"b0000000000000000000000000","title":"Jules Solutions Platform","category":"API_CREDENTIAL","vault":{"id":"v"}}]`
	if _, err := newStore(&fakeOp{list: two}).Find(context.Background()); err == nil {
		t.Error("two items carrying the title: no error")
	}
}
