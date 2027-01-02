// Licensed under the MIT license that can be found in the LICENSE file.

package clone

import "testing"

func TestSlowlyRepairsFieldPointerAcrossNestedCopies(t *testing.T) {
	type intPtr *int
	type node struct {
		n    int
		self *node
	}
	type box struct{ item node }
	type holder struct {
		ref   interface{}
		refs  map[interface{}]*int
		item  *node
		owner *box
	}

	// Visit n before item, then item before its owner. Both copies of n
	// are temporary until the node is copied into the cloned box.
	src := &holder{owner: &box{}}
	src.item = &src.owner.item
	src.item.n = 7
	src.item.self = src.item
	src.ref = intPtr(&src.item.n)
	src.refs = map[interface{}]*int{src.ref: &src.item.n}

	dst := Slowly(src).(*holder)
	if dst.item != &dst.owner.item || dst.item.self != dst.item {
		t.Fatal("the cloned node lost its owner or self-reference")
	}
	want := &dst.owner.item.n
	if dst.ref != intPtr(want) {
		t.Errorf("ref = %T(%p), want intPtr(%p)", dst.ref, dst.ref, want)
	}
	if len(dst.refs) != 1 || dst.refs[intPtr(want)] != want {
		t.Error("map key and value must both point to the final field")
	}
	*dst.ref.(intPtr) = 9
	if dst.item.n != 9 || src.item.n != 7 {
		t.Fatal("writing through the interface should update only the cloned field")
	}
}

func TestSlowlyNestedScalarFieldPointers(t *testing.T) {
	type item struct{ n int }
	type box struct {
		first item
		more  [2]item
	}
	type holder struct {
		early interface{}
		item  *item
		owner *box
		late  *int
	}

	// Both nested fields are copied by value. Visit one field through a
	// temporary copy of its owner and the other only after copying the box.
	src := &holder{owner: &box{}}
	src.item = &src.owner.first
	src.early = &src.item.n
	src.late = &src.owner.more[1].n

	dst := Slowly(src).(*holder)
	if dst.item != &dst.owner.first || dst.early != &dst.owner.first.n {
		t.Error("early pointer did not follow the nested field into the cloned box")
	}
	if dst.late != &dst.owner.more[1].n {
		t.Error("late pointer missed the field in the cloned array")
	}
}

func TestSlowlyNestedStructFieldPointerIdentity(t *testing.T) {
	type fieldNode struct{ P *int }
	type namedMap map[string]*fieldNode
	type holder struct {
		field fieldNode
		ref   *fieldNode
	}
	type root struct {
		Pad int
		H   holder
		M   map[string]*fieldNode
		N   namedMap
	}

	src := &root{}
	src.H.ref = &src.H.field
	src.M = map[string]*fieldNode{"f": src.H.ref}
	src.N = namedMap(src.M)

	dst := Slowly(src).(*root)
	want := &dst.H.field
	if dst.H.ref != want || dst.M["f"] != want || dst.N["f"] != want {
		t.Fatalf("pointers to nested struct field not repaired: ref=%p M=%p N=%p field=%p",
			dst.H.ref, dst.M["f"], dst.N["f"], want)
	}

	delete(dst.N, "f")
	if _, ok := dst.M["f"]; ok {
		t.Fatal("deleting through the named map did not update its plain view")
	}
	if src.M["f"] != &src.H.field {
		t.Fatal("deleting from the clone updated the source map")
	}
}

func TestSlowlyScalarLikeFieldPointerIdentity(t *testing.T) {
	type box struct {
		n int
		p *int
		M map[string]*int
	}

	src := &box{n: 7}
	src.p = &src.n
	src.M = map[string]*int{"n": src.p}

	dst := Slowly(src).(*box)
	if dst.p != &dst.n || dst.M["n"] != &dst.n || *dst.p != 7 {
		t.Fatalf("pointer to scalar-like field not repaired: p=%p M=%p n=%p",
			dst.p, dst.M["n"], &dst.n)
	}
	*dst.p = 9
	if dst.n != 9 || src.n != 7 {
		t.Fatal("writing through the repaired pointer did not affect the cloned field")
	}
}

func TestSlowlyDefinedPointerToFieldIdentity(t *testing.T) {
	type intPtr *int
	type box struct {
		n int
		p intPtr
	}

	src := &box{n: 7}
	src.p = intPtr(&src.n)

	dst := Slowly(src).(*box)
	if dst.p != intPtr(&dst.n) || *dst.p != 7 {
		t.Fatalf("defined pointer to field not repaired: p=%p want=%p", dst.p, &dst.n)
	}
	*dst.p = 11
	if dst.n != 11 || src.n != 7 {
		t.Fatal("writing through the repaired defined pointer did not affect the cloned field")
	}
}

func TestSlowlyArrayElementFieldPointerIdentity(t *testing.T) {
	type box struct {
		n int
		p *int
	}
	type root struct {
		A [2]box
		P *int
	}

	src := &root{}
	src.A[1].n = 9
	src.P = &src.A[1].n

	dst := Slowly(src).(*root)
	if dst.P != &dst.A[1].n || *dst.P != 9 {
		t.Fatalf("pointer to array element field not repaired: P=%p want=%p",
			dst.P, &dst.A[1].n)
	}
}

func TestSlowlySliceElementFieldPointerIdentity(t *testing.T) {
	type box struct {
		n int
		p *int
	}

	src := make([]box, 2)
	src[1].n = 7
	src[0].p = &src[1].n
	src[1].p = &src[1].n

	dst := Slowly(src).([]box)
	if dst[0].p != &dst[1].n || dst[1].p != &dst[1].n {
		t.Fatal("pointers to the second element's field did not follow the cloned slice")
	}
	*dst[0].p = 9
	if dst[1].n != 9 || src[1].n != 7 {
		t.Fatal("writing through the pointer should update only the cloned field")
	}
}

func TestSlowlySliceScalarFieldPointerIdentity(t *testing.T) {
	type item struct{ n int }
	type root struct {
		items []item
		ref   *int
	}

	src := &root{items: []item{{n: 7}}}
	src.ref = &src.items[0].n

	dst := Slowly(src).(*root)
	if dst.ref != &dst.items[0].n || *dst.ref != 7 {
		t.Fatal("pointer to a field in a scalar-only slice element was cloned separately")
	}
}
