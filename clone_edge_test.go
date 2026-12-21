// Copyright 2026 Huan Du. All rights reserved.
// Licensed under the MIT license that can be found in the LICENSE file.

package clone

import (
	"fmt"
	"runtime"
	"testing"
	"unsafe"
)

type privateKinds struct {
	iface interface{}
	fn    func() int
	m     map[string]int
	s     []int
	ch    chan int
	p     *int
	str   string
	arr   [2]string
	up    unsafe.Pointer
}

type privateKindsHolder struct {
	val   privateKinds
	ptr   *privateKinds
	m     map[int]privateKinds
	iface interface{}
}

func newPrivateKinds(n int) privateKinds {
	return privateKinds{
		iface: &n,
		fn:    func() int { return n },
		m:     map[string]int{"n": n},
		s:     []int{n, n + 1},
		ch:    make(chan int, 1),
		p:     &n,
		str:   fmt.Sprintf("value-%d", n),
		arr:   [2]string{"a", fmt.Sprintf("%d", n)},
		up:    unsafe.Pointer(&n),
	}
}

func checkPrivateKindsZero(t *testing.T, where string, got privateKinds) {
	t.Helper()

	if got.iface != nil || got.fn != nil || got.m != nil || got.s != nil ||
		got.p != nil || got.str != "" || got.arr != ([2]string{}) || got.up != nil {
		t.Errorf("%s: zero private fields changed: %+v", where, got)
	}

	// A nil chan is cloned into a new empty chan.
	if got.ch == nil || cap(got.ch) != 0 {
		t.Errorf("%s: nil private chan is not cloned into an empty chan: %v", where, got.ch)
	}
}

// TestClonePrivateZeroFieldsInContainers checks nil and zero private fields of
// every kind through a value, a pointer, a map value and an interface element.
func TestClonePrivateZeroFieldsInContainers(t *testing.T) {
	ptr := privateKinds{}
	src := privateKindsHolder{
		ptr:   &ptr,
		m:     map[int]privateKinds{1: {}},
		iface: privateKinds{},
	}

	for _, cf := range cloneFuncsForTest {
		for _, byPtr := range []bool{false, true} {
			where := fmt.Sprintf("%s(byPtr=%v)", cf.name, byPtr)
			var got privateKindsHolder

			if byPtr {
				got = *cf.fn(&src).(*privateKindsHolder)
			} else {
				got = cf.fn(src).(privateKindsHolder)
			}

			runtime.GC()

			checkPrivateKindsZero(t, where+".val", got.val)
			checkPrivateKindsZero(t, where+".ptr", *got.ptr)
			checkPrivateKindsZero(t, where+".m[1]", got.m[1])
			checkPrivateKindsZero(t, where+".iface", got.iface.(privateKinds))
		}
	}
}

func checkPrivateKindsCloned(t *testing.T, where string, got, src privateKinds, want int) {
	t.Helper()

	if got.p == nil || got.p == src.p || *got.p != want {
		t.Errorf("%s: private pointer is not deep cloned", where)
	}

	if got.iface == nil || got.iface == src.iface {
		t.Errorf("%s: private interface is not deep cloned", where)
	} else if p, ok := got.iface.(*int); !ok || p == src.iface.(*int) || *p != want {
		t.Errorf("%s: private interface holds the wrong value", where)
	}

	if got.fn == nil || got.fn() != want {
		t.Errorf("%s: private func is wrong", where)
	}

	if got.str != src.str || got.arr != src.arr {
		t.Errorf("%s: private scalar fields are wrong: %q %v", where, got.str, got.arr)
	}

	// unsafe.Pointer is a scalar and is copied by value.
	if got.up != src.up || *(*int)(got.up) != want {
		t.Errorf("%s: private unsafe.Pointer is wrong", where)
	}

	if got.ch == nil || got.ch == src.ch || cap(got.ch) != cap(src.ch) {
		t.Errorf("%s: private chan is not cloned correctly", where)
	} else {
		got.ch <- want

		select {
		case <-src.ch:
			t.Errorf("%s: private chan is shared with the source", where)
		default:
		}
	}

	if got.m == nil || len(got.m) != len(src.m) || got.m["n"] != want {
		t.Errorf("%s: private map is wrong: %v", where, got.m)
	} else {
		got.m["n"] = -1

		if src.m["n"] != want {
			t.Errorf("%s: private map is shared with the source", where)
		}
	}

	if got.s == nil || len(got.s) != len(src.s) || got.s[0] != want || got.s[1] != want+1 {
		t.Errorf("%s: private slice is wrong: %v", where, got.s)
	} else {
		got.s[0] = -1

		if src.s[0] != want {
			t.Errorf("%s: private slice is shared with the source", where)
		}
	}
}

// TestClonePrivateFieldsInContainers checks populated private fields of every
// kind through a value, a pointer, a map value and an interface element.
func TestClonePrivateFieldsInContainers(t *testing.T) {
	ptr := newPrivateKinds(100)
	src := privateKindsHolder{
		val:   newPrivateKinds(1),
		ptr:   &ptr,
		m:     map[int]privateKinds{2: newPrivateKinds(2)},
		iface: newPrivateKinds(3),
	}

	for _, cf := range cloneFuncsForTest {
		for _, byPtr := range []bool{false, true} {
			where := fmt.Sprintf("%s(byPtr=%v)", cf.name, byPtr)
			var got privateKindsHolder

			if byPtr {
				got = *cf.fn(&src).(*privateKindsHolder)
			} else {
				got = cf.fn(src).(privateKindsHolder)
			}

			runtime.GC()

			checkPrivateKindsCloned(t, where+".val", got.val, src.val, 1)
			checkPrivateKindsCloned(t, where+".ptr", *got.ptr, *src.ptr, 100)
			checkPrivateKindsCloned(t, where+".m[2]", got.m[2], src.m[2], 2)
			checkPrivateKindsCloned(t, where+".iface", got.iface.(privateKinds), src.iface.(privateKinds), 3)
		}
	}
}

type skipNested struct {
	p *int
	s string
}

type skipPointerKinds struct {
	keep    *int
	iface   interface{}     `clone:"-"`
	arr     [2]string       `clone:"-"`
	fn      func() int      `clone:"-"`
	ch      chan int        `clone:"-"`
	m       map[string]*int `clone:"-"`
	s       []*int          `clone:"-"`
	up      unsafe.Pointer  `clone:"-"`
	nested  skipNested      `clone:"-"`
	alias   *int            `clone:"skip"`
	aliasM  map[int]*int    `clone:"skip"`
	aliasCh chan int        `clone:"skip"`
}

type skipKindsHolder struct {
	val   skipPointerKinds
	ptr   *skipPointerKinds
	m     map[int]skipPointerKinds
	iface interface{}
}

func newSkipPointerKinds(n int) skipPointerKinds {
	return skipPointerKinds{
		keep:    &n,
		iface:   &n,
		arr:     [2]string{"a", "b"},
		fn:      func() int { return n },
		ch:      make(chan int, 1),
		m:       map[string]*int{"n": &n},
		s:       []*int{&n},
		up:      unsafe.Pointer(&n),
		nested:  skipNested{p: &n, s: "nested"},
		alias:   &n,
		aliasM:  map[int]*int{1: &n},
		aliasCh: make(chan int, 1),
	}
}

func checkSkipPointerKinds(t *testing.T, where string, got, src skipPointerKinds, want int) {
	t.Helper()

	if got.keep == nil || got.keep == src.keep || *got.keep != want {
		t.Errorf("%s: kept field is not deep cloned", where)
	}

	if got.iface != nil || got.arr != ([2]string{}) || got.fn != nil || got.ch != nil ||
		got.m != nil || got.s != nil || got.up != nil || got.nested != (skipNested{}) ||
		got.alias != nil || got.aliasM != nil || got.aliasCh != nil {
		t.Errorf("%s: skipped pointer fields are not zero: %+v", where, got)
	}

	if src.iface == nil || src.arr == ([2]string{}) || src.fn == nil || src.ch == nil ||
		src.m == nil || src.s == nil || src.up == nil || src.nested.p == nil ||
		src.alias == nil || src.aliasM == nil || src.aliasCh == nil {
		t.Errorf("%s: skipped fields of the source were changed", where)
	}
}

// TestCloneSkipFieldsPointerKinds checks that skipped fields holding pointers
// of every kind are zeroed by typed stores, while the kept fields are still
// deep cloned.
func TestCloneSkipFieldsPointerKinds(t *testing.T) {
	ptr := newSkipPointerKinds(100)
	src := skipKindsHolder{
		val:   newSkipPointerKinds(1),
		ptr:   &ptr,
		m:     map[int]skipPointerKinds{2: newSkipPointerKinds(2)},
		iface: newSkipPointerKinds(3),
	}

	for _, cf := range cloneFuncsForTest {
		for _, byPtr := range []bool{false, true} {
			where := fmt.Sprintf("%s(byPtr=%v)", cf.name, byPtr)
			var got skipKindsHolder

			if byPtr {
				got = *cf.fn(&src).(*skipKindsHolder)
			} else {
				got = cf.fn(src).(skipKindsHolder)
			}

			runtime.GC()

			checkSkipPointerKinds(t, where+".val", got.val, src.val, 1)
			checkSkipPointerKinds(t, where+".ptr", *got.ptr, *src.ptr, 100)
			checkSkipPointerKinds(t, where+".m[2]", got.m[2], src.m[2], 2)
			checkSkipPointerKinds(t, where+".iface", got.iface.(skipPointerKinds), src.iface.(skipPointerKinds), 3)
		}
	}
}

type skipOnlyArrayHolder struct {
	arr [2]onlySkips
	m   map[int][2]onlySkips
}

// TestCloneSkipFieldsInArrays checks structs with only skipped fields inside
// arrays and maps of arrays.
func TestCloneSkipFieldsInArrays(t *testing.T) {
	src := skipOnlyArrayHolder{
		arr: [2]onlySkips{newOnlySkips(1), newOnlySkips(2)},
		m:   map[int][2]onlySkips{3: {newOnlySkips(3), newOnlySkips(4)}},
	}

	for _, cf := range cloneFuncsForTest {
		got := cf.fn(src).(skipOnlyArrayHolder)
		runtime.GC()

		checkOnlySkips(t, cf.name+".arr[0]", got.arr[0], src.arr[0])
		checkOnlySkips(t, cf.name+".arr[1]", got.arr[1], src.arr[1])
		checkOnlySkips(t, cf.name+".m[3][0]", got.m[3][0], src.m[3][0])
		checkOnlySkips(t, cf.name+".m[3][1]", got.m[3][1], src.m[3][1])
	}
}

// TestCloneDefinedPointerWithSkippedField checks skipped fields when the
// struct is reached through a defined pointer type.
func TestCloneDefinedPointerWithSkippedField(t *testing.T) {
	type record struct {
		keep *int
		skip *int `clone:"-"`
	}
	type recordPtr *record

	n := 42
	src := recordPtr(&record{keep: &n, skip: &n})

	for _, cf := range cloneFuncsForTest {
		got, ok := cf.fn(src).(recordPtr)
		runtime.GC()

		if !ok || got == nil || got == src || got.keep == nil || got.keep == src.keep ||
			*got.keep != n || got.skip != nil {
			t.Fatalf("%s: defined pointer with skipped field is cloned wrong: %+v", cf.name, got)
		}
	}
}

// TestSlowlyCycleWithSkippedField checks that a cycle is preserved while a
// skipped pointer field is cleared.
func TestSlowlyCycleWithSkippedField(t *testing.T) {
	type node struct {
		next *node
		skip *int `clone:"-"`
	}

	n := 5
	src := &node{skip: &n}
	src.next = src

	got := Slowly(src).(*node)
	runtime.GC()

	if got == src || got.next != got || got.skip != nil {
		t.Fatalf("cycle with skipped field is cloned wrong: %+v", got)
	}

	if src.skip == nil || *src.skip != n {
		t.Fatal("source was changed")
	}
}

// TestClonePrivateScalarSlicesInInterfaces checks private scalar slices held
// in interface values and slices of interfaces.
func TestClonePrivateScalarSlicesInInterfaces(t *testing.T) {
	src := map[string]interface{}{
		"direct": newPrivateScalarSlices(10),
		"nested": []interface{}{newPrivateScalarSlices(20)},
	}

	for _, cf := range cloneFuncsForTest {
		got := cf.fn(src).(map[string]interface{})
		runtime.GC()

		direct := got["direct"].(privateScalarSlices)
		checkPrivateScalarSlices(t, cf.name+".direct", direct, src["direct"].(privateScalarSlices), 10)

		nested := got["nested"].([]interface{})[0].(privateScalarSlices)
		checkPrivateScalarSlices(t, cf.name+".nested[0]", nested, src["nested"].([]interface{})[0].(privateScalarSlices), 20)
	}
}
