// Licensed under the MIT license that can be found in the LICENSE file.

package clone

import "testing"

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

func TestSlowlyNestedArrayFieldPointerIdentity(t *testing.T) {
	type cell struct {
		value int
		link  *int
	}
	type row [2]cell

	var src [2]row
	src[1][1].value = 7
	src[0][0].link = &src[1][1].value
	src[1][1].link = &src[1][1].value

	check := func(t *testing.T, dst []row) {
		t.Helper()
		if dst[0][0].link != &dst[1][1].value || dst[1][1].link != &dst[1][1].value {
			t.Fatal("pointers to the last cell's field did not follow the cloned row")
		}
		*dst[0][0].link = 9
		if dst[1][1].value != 9 || src[1][1].value != 7 {
			t.Fatal("writing through the pointer should update only the cloned cell")
		}
	}

	t.Run("array", func(t *testing.T) {
		check(t, Slowly(&src).(*[2]row)[:])
	})
	t.Run("slice", func(t *testing.T) {
		check(t, Slowly(src[:]).([]row))
	})
}
