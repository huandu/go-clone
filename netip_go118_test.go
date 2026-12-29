// Copyright 2026 Huan Du. All rights reserved.
// Licensed under the MIT license that can be found in the LICENSE file.

//go:build go1.18
// +build go1.18

package clone

import (
	"net/netip"
	"testing"
)

func TestCloneNetipTypes(t *testing.T) {
	addrs := []netip.Addr{
		netip.MustParseAddr("192.168.0.1"),
		netip.MustParseAddr("::ffff:192.168.0.1"),
		netip.MustParseAddr("fe80::1%eth0"),
		{},
	}
	for _, addr := range addrs {
		cloned := Clone(addr).(netip.Addr)
		if cloned != addr {
			t.Errorf("Clone(%v) = %v, want an equal Addr", addr, cloned)
		}
		if cloned.Compare(addr) != 0 {
			t.Errorf("Clone(%v).Compare(original) = %d, want 0", addr, cloned.Compare(addr))
		}
	}

	prefix := netip.MustParsePrefix("192.168.0.0/24")
	if cloned := Clone(prefix).(netip.Prefix); cloned != prefix {
		t.Errorf("Clone(%v) = %v, want an equal Prefix", prefix, cloned)
	}

	addrPort := netip.MustParseAddrPort("[fe80::1%eth0]:8080")
	if cloned := Clone(addrPort).(netip.AddrPort); cloned != addrPort {
		t.Errorf("Clone(%v) = %v, want an equal AddrPort", addrPort, cloned)
	}

	// A cloned Addr must still work as the same map key.
	type holder struct{ Addr netip.Addr }
	original := holder{Addr: addrs[2]}
	cloned := Clone(original).(holder)
	m := map[netip.Addr]string{original.Addr: "found"}
	if m[cloned.Addr] != "found" {
		t.Errorf("cloned Addr %v does not look up the original key %v", cloned.Addr, original.Addr)
	}
}
