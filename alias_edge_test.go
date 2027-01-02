// Licensed under the MIT license that can be found in the LICENSE file.

package clone

import (
	"reflect"
	"testing"
)

func TestSlowlyMapAliasesNestedAndDistinctKeyTypes(t *testing.T) {
	type namedMap map[string]interface{}
	type otherMap map[string]interface{}
	type namedKey string
	type namedKeyMap map[namedKey]int

	// A cycle through interface-wrapped named views must share one cloned map.
	src := map[string]interface{}{}
	src["self"] = namedMap(src)
	src["other"] = otherMap(src)
	dst := Slowly(src).(map[string]interface{})
	dst["self"].(namedMap)["x"] = 1
	if dst["other"].(otherMap)["x"] != 1 || dst["x"] != 1 {
		t.Fatal("nested named views of the same map do not share writes")
	}
	if _, ok := src["x"]; ok {
		t.Fatal("writing to the clone updated the source map")
	}

	// Maps with different underlying key types must stay independent.
	alias := namedKeyMap{"a": 1}
	fixed := Slowly(struct {
		Plain map[string]int
		Named namedKeyMap
	}{
		Plain: map[string]int{"a": 1},
		Named: alias,
	}).(struct {
		Plain map[string]int
		Named namedKeyMap
	})
	fixed.Plain["a"] = 9
	if fixed.Named["a"] != 1 {
		t.Fatal("maps with different key types were incorrectly merged")
	}
}

func TestSlowlyMapAliasWithIndirectFieldPointer(t *testing.T) {
	type target struct{ P *int }
	type namedMap map[string]*target
	type holder struct {
		ref   **target
		box   *interface{}
		field target
		M     map[string]*target
		N     namedMap
	}

	src := &holder{}
	src.field.P = new(int)
	ptr := &src.field
	src.ref = &ptr
	var box interface{} = &src.field
	src.box = &box
	src.M = map[string]*target{"f": ptr}
	src.N = namedMap(src.M)

	dst := Slowly(src).(*holder)
	if *dst.ref != &dst.field || *dst.box != &dst.field ||
		dst.M["f"] != &dst.field || dst.N["f"] != &dst.field {
		t.Fatalf("not all views repaired to the cloned field: ref=%p box=%p M=%p N=%p field=%p",
			*dst.ref, *dst.box, dst.M["f"], dst.N["f"], &dst.field)
	}
	delete(dst.N, "f")
	if _, ok := dst.M["f"]; ok {
		t.Fatal("deleting through the named map did not update its plain view")
	}
	if src.M["f"] != &src.field {
		t.Fatal("deleting from the clone updated the source map")
	}
}

func TestSetCustomFuncRemoveMultiLevelPointer(t *testing.T) {
	type item struct{ N int }

	a := FromHeap()
	a.SetCustomFunc(reflect.TypeOf((***item)(nil)), func(_ *Allocator, old, dst reflect.Value) {
		dst.Set(reflect.ValueOf(item{N: 2}))
	})

	clone := func() int {
		child := NewAllocator(nil, &AllocatorMethods{Parent: a})
		return MakeCloner(child).Clone(&item{N: 1}).(*item).N
	}
	if got := clone(); got != 2 {
		t.Fatalf("before removal: got %d, want 2", got)
	}

	a.SetCustomFunc(reflect.TypeOf((**item)(nil)), nil)
	if got := clone(); got != 1 {
		t.Fatalf("after removal via **item: got %d, want 1", got)
	}
}

type ptrNode struct {
	V         int
	self      *ptrNode
	namedSelf ptrNodePtr
}

type ptrNodePtr *ptrNode

type ptrTarget struct{ P *int }
type ptrTargetPtr *ptrTarget

func TestSlowlyDefinedPointerSharesIdentity(t *testing.T) {
	src := &ptrNode{V: 1}
	src.self = src
	src.namedSelf = ptrNodePtr(src)

	dst := Slowly(src).(*ptrNode)
	if dst.self != dst {
		t.Fatal("plain self pointer was not repaired")
	}
	if (*ptrNode)(dst.namedSelf) != dst {
		t.Fatal("defined pointer type did not share the cloned object")
	}
	dst.namedSelf.V = 2
	if dst.V != 2 || src.V != 1 {
		t.Fatal("defined pointer view did not share writes with the plain pointer view")
	}

	// Reverse order: the first view of the pointee uses the defined pointer type.
	alias := ptrNodePtr(src)
	rev := Slowly(struct {
		Named ptrNodePtr
		Plain *ptrNode
	}{Named: alias, Plain: src}).(struct {
		Named ptrNodePtr
		Plain *ptrNode
	})
	if rev.Plain != (*ptrNode)(rev.Named) {
		t.Fatal("defined pointer seen first did not share identity with the plain pointer")
	}
}

func TestSlowlyDefinedPointerInvalidRepair(t *testing.T) {
	type namedValMap map[string]ptrTargetPtr
	type namedKeyMap map[ptrTargetPtr]int
	type holder struct {
		field ptrTarget
		ref   *ptrTarget
		M     namedValMap
		K     namedKeyMap
		S     []ptrTargetPtr
		A     [1]ptrTargetPtr
		I     interface{}
	}

	src := &holder{}
	src.ref = &src.field
	p := ptrTargetPtr(src.ref)
	src.M = namedValMap{"f": p}
	src.K = namedKeyMap{p: 42}
	src.S = []ptrTargetPtr{p}
	src.A = [1]ptrTargetPtr{p}
	src.I = p

	dst := Slowly(src).(*holder)
	want := &dst.field
	if dst.ref != want {
		t.Fatalf("ref = %p, want %p", dst.ref, want)
	}
	if (*ptrTarget)(dst.M["f"]) != want {
		t.Fatalf("map value = %p, want %p", dst.M["f"], want)
	}
	for k, v := range dst.K {
		if (*ptrTarget)(k) != want || v != 42 {
			t.Fatalf("map key = %p, want %p (value %d)", k, want, v)
		}
	}
	if (*ptrTarget)(dst.S[0]) != want {
		t.Fatalf("slice elem = %p, want %p", dst.S[0], want)
	}
	if (*ptrTarget)(dst.A[0]) != want {
		t.Fatalf("array elem = %p, want %p", dst.A[0], want)
	}
	if (*ptrTarget)(dst.I.(ptrTargetPtr)) != want {
		t.Fatalf("interface elem = %p, want %p", dst.I, want)
	}
}

func TestSlowlyPreservesDefinedPointerInInterfaceDuringRepair(t *testing.T) {
	type intPtr *int
	type box struct{ n int }
	type holder struct {
		ref  interface{}
		keys map[interface{}]int
		box  *box
	}

	// Visit the pointers before their owner so they need repair once box is cloned.
	src := &holder{box: &box{n: 7}}
	p := &src.box.n
	src.ref = intPtr(p)
	src.keys = map[interface{}]int{p: 1, intPtr(p): 2}

	dst := Slowly(src).(*holder)
	if dst.box == src.box || dst.box.n != 7 {
		t.Fatal("expected an independent copy of the box")
	}
	want := &dst.box.n
	if dst.ref != intPtr(want) {
		t.Errorf("ref = %T(%p), want intPtr(%p)", dst.ref, dst.ref, want)
	}
	if len(dst.keys) != 2 || dst.keys[want] != 1 || dst.keys[intPtr(want)] != 2 {
		t.Errorf("plain and defined pointer keys were not preserved: %#v", dst.keys)
	}
}
