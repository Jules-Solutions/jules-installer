package gate

import (
	"net"
	"net/netip"
	"slices"
	"strings"
)

// SameRanges reports whether two lists name the same addresses, whatever the order and the spelling. Windows answers
// an IPv4 range with its mask, "100.64.0.0/255.192.0.0" for the "100.64.0.0/10" it was given, so a rule read back is
// compared as ranges, never as text. An entry that is no address or range ("LocalSubnet") equals only itself.
func SameRanges(a, b []string) bool {
	x, y := rangesOf(a), rangesOf(b)
	return slices.Equal(x, y)
}

func rangesOf(list []string) []string {
	out := make([]string, 0, len(list))
	for _, s := range list {
		out = append(out, rangeOf(s))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// rangeOf is the one spelling of an address or range: "<first address>/<prefix length>".
func rangeOf(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	addr, size, isRange := strings.Cut(s, "/")
	ip, err := netip.ParseAddr(addr)
	if err != nil {
		return s
	}
	if !isRange {
		return netip.PrefixFrom(ip, ip.BitLen()).String()
	}
	if mask := net.ParseIP(size).To4(); mask != nil && ip.Is4() {
		ones, bits := net.IPMask(mask).Size()
		if bits == 0 {
			return s // 255.0.255.0 is no prefix
		}
		return netip.PrefixFrom(ip, ones).Masked().String()
	}
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return s
	}
	return p.Masked().String()
}
