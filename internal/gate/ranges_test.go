package gate

import "testing"

// Windows' own spellings, as read from real PCs: an IPv4 range comes back with its mask, an IPv6 one with its prefix.
func TestSameRanges(t *testing.T) {
	setup := []string{"100.64.0.0/10", "fd7a:115c:a1e0::/48"}
	for _, same := range [][]string{
		{"100.64.0.0/255.192.0.0", "fd7a:115c:a1e0::/48"},
		{"FD7A:115C:A1E0::/48", "100.64.0.0/10"},
		{"fd7a:115c:a1e0:0:0:0:0:0/48", "100.64.0.0/255.192.0.0"},
	} {
		if !SameRanges(same, setup) {
			t.Errorf("%v is read as another set than %v", same, setup)
		}
	}
	for _, other := range [][]string{
		nil,
		{"100.64.0.0/255.192.0.0"},
		{"100.64.0.0/255.255.0.0", "fd7a:115c:a1e0::/48"},
		{"100.64.0.0/9", "fd7a:115c:a1e0::/48"},
		{"100.64.0.0/255.0.192.0", "fd7a:115c:a1e0::/48"},
		{"100.64.0.0/10", "fd7a:115c:a1e0::/48", "10.0.0.5"},
		{"Any"},
		{"LocalSubnet", "fd7a:115c:a1e0::/48"},
	} {
		if SameRanges(other, setup) {
			t.Errorf("%v passes for %v", other, setup)
		}
	}
	if !SameRanges([]string{"10.0.0.5"}, []string{"10.0.0.5/255.255.255.255"}) || !SameRanges([]string{"LocalSubnet"}, []string{"localsubnet"}) {
		t.Error("one address, or a named set, does not equal itself")
	}
}
