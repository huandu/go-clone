// Copyright 2019 Huan Du. All rights reserved.
// Licensed under the MIT license that can be found in the LICENSE file.

//go:build go1.18
// +build go1.18

package clone

import (
	"net/netip"
	"reflect"
)

func init() {
	// netip.Addr holds a pointer to an interned value that encodes whether
	// the address is IPv4, IPv4-in-IPv6, or carries a zone. Deep cloning
	// that pointer breaks the encoding: a cloned 192.168.0.1 compares
	// unequal to the original and no longer works as the same map key.
	// Addr is documented as comparable and usable as a map key, so copy
	// it (and the types built on it) by value, like time.Time.
	MarkAsScalar(reflect.TypeOf(netip.Addr{}))
	MarkAsScalar(reflect.TypeOf(netip.Prefix{}))
	MarkAsScalar(reflect.TypeOf(netip.AddrPort{}))
}
