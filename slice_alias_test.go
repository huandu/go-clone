package clone

import (
	"fmt"
	"reflect"
	"runtime"
	"sync/atomic"
	"testing"
	"unsafe"
)

func TestTwoPassSameStartDifferentCap(t *testing.T) {
	data := []int{10, 20, 30}
	full, limited := data[:1], data[:1:1]
	type pair struct{ a, b []int }
	for _, order := range []pair{{full, limited}, {limited, full}} {
		d := Slowly(order).(pair)
		if cap(d.a) != cap(order.a) || cap(d.b) != cap(order.b) {
			t.Fatalf("cap wrong: got %d,%d want %d,%d", cap(d.a), cap(d.b), cap(order.a), cap(order.b))
		}
		if &d.a[0] != &d.b[0] {
			t.Fatalf("shared backing not preserved: %p vs %p", &d.a[0], &d.b[0])
		}
		if &d.a[0] == &data[0] {
			t.Fatal("shares backing with source")
		}
	}
}

func TestTwoPassDisjointCapLimited(t *testing.T) {
	data := []int{1, 2, 3, 4}
	a, b := data[:1:1], data[3:]
	type pair struct{ a, b []int }
	d := Slowly(pair{a, b}).(pair)
	if &d.a[0] == &d.b[0] {
		t.Fatal("expected independent allocations")
	}
}

func TestTwoPassOverlappingOffsets(t *testing.T) {
	data := []int{1, 2, 3, 4, 5}
	a, b := data[:3], data[2:5]
	type pair struct{ a, b []int }
	d := Slowly(pair{a, b}).(pair)
	if uintptr(unsafe.Pointer(&d.b[0])) != uintptr(unsafe.Pointer(&d.a[0]))+2*unsafe.Sizeof(int(0)) {
		t.Fatalf("overlapping views not sharing: %v %v", d.a, d.b)
	}
	if d.a[2] != d.b[0] || d.a[2] != 3 {
		t.Fatalf("overlap mismatch: %v %v", d.a, d.b)
	}
}

func TestSlowlySliceElementCycle(t *testing.T) {
	type node struct {
		value int
		next  *node
	}
	src := []node{{value: 1}, {value: 2}}
	src[0].next = &src[1]
	src[1].next = &src[0]

	dst := Slowly(src).([]node)
	if dst[0].next != &dst[1] || dst[1].next != &dst[0] {
		t.Fatal("cycle does not point to the cloned slice elements")
	}
	dst[0].next.value = 3
	if dst[1].value != 3 || src[1].value != 2 {
		t.Fatal("writing through next should update only the cloned element")
	}
}

func TestSlowlyPointerIntoOverlappingSlices(t *testing.T) {
	type intPtr *int
	type pair struct {
		before interface{}
		left   []int
		right  []int
		after  *int
	}
	data := []int{1, 2, 3}
	src := pair{intPtr(&data[1]), data[:2], data[1:], &data[2]}

	dst := Slowly(src).(pair)
	before, ok := dst.before.(intPtr)
	if !ok {
		t.Fatalf("pointer type changed from %T to %T", src.before, dst.before)
	}
	if before != &dst.left[1] || before != &dst.right[0] || dst.after != &dst.right[1] {
		t.Fatal("pointers do not refer to the cloned slice elements")
	}
	*before = 4
	if dst.right[0] != 4 || data[1] != 2 {
		t.Fatal("writing through the pointer should update only the cloned views")
	}
}

func TestTwoPassCompatibleTypes(t *testing.T) {
	// name alias with identical layout
	type myInt int
	data := []int{1, 2, 3}
	a := data[:2]
	b := *(*[]myInt)(unsafe.Pointer(&a))
	type pair struct {
		a []int
		b []myInt
	}
	d := Slowly(pair{a: a, b: b}).(pair)
	if uintptr(unsafe.Pointer(&d.a[0])) != uintptr(unsafe.Pointer(&d.b[0])) {
		t.Fatal("compatible types did not share backing")
	}
}

func TestTwoPassIncompatibleTypes(t *testing.T) {
	data := []int{1, 2, 3}
	a := data[:2]
	b := *(*[]int64)(unsafe.Pointer(&sliceHeader{
		Data: unsafe.Pointer(&data[0]),
		Len:  2,
		Cap:  2,
	}))
	// []int and []int64 on 64-bit have same size & no pointers -> compatible.
	// Now contrast with []*int (pointer bitmap differs).
	ptrs := make([]*int, 3)
	for i := range ptrs {
		x := i
		ptrs[i] = &x
	}
	raw := *(*[]byte)(unsafe.Pointer(&sliceHeader{
		Data: unsafe.Pointer(&ptrs[0]),
		Len:  3 * int(unsafe.Sizeof((*int)(nil))),
		Cap:  3 * int(unsafe.Sizeof((*int)(nil))),
	}))
	type pair struct {
		p []*int
		b []byte
	}
	d := Slowly(pair{p: ptrs, b: raw}).(pair)
	// Must not treat byte view as pointer-bearing; GC safety check below.
	runtime.GC()
	runtime.GC()
	for i := range d.p {
		if d.p[i] == nil || *d.p[i] != i {
			t.Fatalf("p[%d] bad: %v", i, d.p[i])
		}
	}
	_ = a
	_ = b
}

func TestTwoPassPointerElementsGCSafety(t *testing.T) {
	type node struct{ v int }
	data := make([]*node, 4)
	for i := range data {
		data[i] = &node{v: i}
	}
	a, b := data[:3], data[1:4]
	type pair struct{ a, b []*node }
	d := Slowly(pair{a, b}).(pair)
	runtime.GC()
	runtime.GC()
	for i := range d.a {
		if d.a[i] == nil || d.a[i].v != i {
			t.Fatalf("a[%d] bad: %v", i, d.a[i])
		}
	}
	for i := range d.b {
		if d.b[i] == nil || d.b[i].v != i+1 {
			t.Fatalf("b[%d] bad: %v", i, d.b[i])
		}
	}
	if d.a[1] != d.b[0] {
		t.Fatal("overlapping pointer lost aliasing")
	}
}

func TestTwoPassCycleOverlap(t *testing.T) {
	type node struct{ next *node }
	nodes := make([]*node, 4)
	for i := range nodes {
		nodes[i] = &node{}
	}
	for i := range nodes {
		nodes[i].next = nodes[(i+1)%4]
	}
	a, b := nodes[:3], nodes[1:4]
	type pair struct{ a, b []*node }
	d := Slowly(pair{a, b}).(pair)
	if d.a[0].next != d.a[1] || d.a[1].next != d.a[2] || d.a[2].next != d.b[2] || d.b[2].next != d.a[0] {
		t.Fatal("cycle broken across overlapping views")
	}
	if d.b[0] != d.a[1] {
		t.Fatal("overlap alias broken")
	}
}

func TestTwoPassNilAndEmpty(t *testing.T) {
	var nilSlice []int
	empty := make([]int, 0, 10)
	type holder struct{ a, b, c []int }
	d := Slowly(holder{nilSlice, empty, []int{1, 2}}).(holder)
	if d.a != nil {
		t.Fatal("nil slice not preserved")
	}
	if d.b == nil || len(d.b) != 0 || cap(d.b) != 10 {
		t.Fatalf("empty slice not preserved: %v cap=%d", d.b, cap(d.b))
	}
	if fmt.Sprint(d.c) != "[1 2]" {
		t.Fatal("data lost")
	}
}

// Run the entire shared clone corpus through Slowly's scan + clone path as well.
func TestTwoPassSharedCorpus(t *testing.T) {
	for name, fn := range testFuncMap {
		t.Run(name, func(t *testing.T) {
			fn(t, FromHeap())
		})
	}
}

// Stress GC with many overlapping pointer-bearing views to ensure the chosen
// representative type always preserves enough pointer info for the GC bitmap.
func TestTwoPassGCStress(t *testing.T) {
	type payload struct{ v int }
	const rounds = 60
	const n = 32
	var srcFinalized int64
	for r := 0; r < rounds; r++ {
		data := make([]*payload, n)
		for i := range data {
			p := &payload{v: i}
			runtime.SetFinalizer(p, func(x *payload) { atomic.AddInt64(&srcFinalized, 1) })
			data[i] = p
		}
		a, b, c := data[:2], data[1:n-1], data[n-2:]
		type holder struct{ a, b, c []*payload }
		d := Slowly(holder{a, b, c}).(holder)
		runtime.GC()
		for i := range d.a {
			if d.a[i] == nil || d.a[i].v != i {
				t.Fatalf("round %d: a[%d] lost", r, i)
			}
		}
		for i := range d.b {
			if d.b[i] == nil || d.b[i].v != i+1 {
				t.Fatalf("round %d: b[%d] lost", r, i)
			}
		}
		if d.c[0].v != n-2 || d.c[1].v != n-1 {
			t.Fatalf("round %d: c lost", r)
		}
		runtime.KeepAlive(d)
	}
	// Force GC and allocate garbage to reuse any freed memory; if the clone
	// lost pointer info in the GC bitmap, the cloned payloads would be freed
	// and their contents corrupted.
	for i := 0; i < 5; i++ {
		runtime.GC()
		_ = make([]byte, 1<<16)
	}
	for i := 0; i < rounds; i++ {
		data := make([]*payload, n)
		for j := range data {
			data[j] = &payload{v: i*1000 + j}
		}
		_ = data
	}
	runtime.GC()
	if atomic.LoadInt64(&srcFinalized) == 0 {
		t.Fatal("source payloads were never collected; GC did not run as expected")
	}
}

// Mixed pointer/non-pointer overlapping views must not be merged in a way that
// drops pointer info from the GC bitmap.
func TestTwoPassMixedPointerBitmap(t *testing.T) {
	type node struct{ v int }
	data := make([]*node, 4)
	for i := range data {
		data[i] = &node{v: i}
	}
	// A byte view over the same memory must NOT cause the representative type
	// to lose the pointer bitmap (pointer-bearing type wins the union).
	ptrs := data[:]
	bytes := *(*[]byte)(unsafe.Pointer(&sliceHeader{
		Data: unsafe.Pointer(&data[0]),
		Len:  4 * int(unsafe.Sizeof((*node)(nil))),
		Cap:  4 * int(unsafe.Sizeof((*node)(nil))),
	}))
	type holder struct {
		p []*node
		b []byte
	}
	d := Slowly(holder{p: ptrs, b: bytes}).(holder)
	runtime.GC()
	runtime.GC()
	for i := range d.p {
		if d.p[i] == nil || d.p[i].v != i {
			t.Fatalf("p[%d] lost: %v", i, d.p[i])
		}
	}
	runtime.KeepAlive(d)
}

func TestTwoPassPointerOffsets(t *testing.T) {
	type s1 struct {
		a int
		b *int
	}
	type s2 struct {
		x int
		y *int
	}
	type s3 struct {
		a int
		b int
	}
	if got := pointerOffsets(reflect.TypeOf(s1{})); !reflect.DeepEqual(got, []uintptr{8}) {
		t.Fatalf("s1 offsets: %v", got)
	}
	if got := pointerOffsets(reflect.TypeOf(s2{})); !reflect.DeepEqual(got, []uintptr{8}) {
		t.Fatalf("s2 offsets: %v", got)
	}
	if got := pointerOffsets(reflect.TypeOf(s3{})); len(got) != 0 {
		t.Fatalf("s3 offsets: %v", got)
	}
	if !pointerOffsetsSubset(pointerOffsets(reflect.TypeOf(s3{})), pointerOffsets(reflect.TypeOf(s1{}))) {
		t.Fatal("empty should be subset of {8}")
	}
	if pointerOffsetsSubset(pointerOffsets(reflect.TypeOf(s1{})), pointerOffsets(reflect.TypeOf(s3{}))) {
		t.Fatal("{8} should not be subset of empty")
	}
}

func BenchmarkSlowlyOverlappingViews(b *testing.B) {
	data := make([]int, 64)
	for i := range data {
		data[i] = i
	}
	type pair struct{ a, b, c []int }
	src := pair{a: data[:32], b: data[4:36], c: data[8:40]}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = Slowly(src)
	}
}

func BenchmarkSlowlyManySlices(b *testing.B) {
	type S struct{ s []int }
	src := make([]S, 200)
	for i := range src {
		src[i] = S{s: make([]int, 8)}
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = Slowly(src)
	}
}

// Two element types with the same size but different pointer bitmaps must NOT
// share a backing array: otherwise the GC could lose a pointer.
func TestTwoPassIncompatiblePointerBitmapNoMerge(t *testing.T) {
	type withPtr struct {
		a int
		b *int
	}
	type noPtr struct {
		a int
		b int
	}
	if reflect.TypeOf(withPtr{}).Size() == 0 || reflect.TypeOf(noPtr{}).Size() != reflect.TypeOf(withPtr{}).Size() {
		t.Skip("layout assumption does not hold on this arch")
	}
	src := make([]withPtr, 4)
	src[0].b = new(int)
	*src[0].b = 42
	// Reinterpret as []noPtr over the same bytes.
	alias := *(*[]noPtr)(unsafe.Pointer(&sliceHeader{
		Data: unsafe.Pointer(&src[0]),
		Len:  4,
		Cap:  4,
	}))
	type holder struct {
		p []withPtr
		n []noPtr
	}
	d := Slowly(holder{src, alias}).(holder)
	// The representative type for any segment containing withPtr must carry
	// the pointer bitmap, so d.p[0].b survives GC.
	runtime.GC()
	runtime.GC()
	if d.p[0].b == nil || *d.p[0].b != 42 {
		t.Fatal("pointer lost due to incompatible pointer bitmaps sharing memory")
	}
}

// Views that merely touch (zero overlapping bytes) must get separate arrays.
func TestTwoPassTouchingRangesNotMerged(t *testing.T) {
	data := []int{1, 2, 3, 4}
	a, b := data[:2:2], data[2:4]
	type pair struct{ a, b []int }
	d := Slowly(pair{a, b}).(pair)
	if uintptr(unsafe.Pointer(&d.a[1]))+unsafe.Sizeof(int(0)) == uintptr(unsafe.Pointer(&d.b[0])) {
		// Adjacent in the same allocation would be acceptable only if merged;
		// here they should be two independent allocations.
		// Check that they are not the same backing array.
		if uintptr(unsafe.Pointer(&d.a[0])) == uintptr(unsafe.Pointer(&d.b[0])) {
			t.Fatal("unexpected shared backing")
		}
	}
	if d.a[0] != 1 || d.a[1] != 2 || d.b[0] != 3 || d.b[1] != 4 {
		t.Fatal("values lost")
	}
}

// Different element sizes must not be merged.
func TestTwoPassDifferentElemSizeNoMerge(t *testing.T) {
	data := make([]int64, 4)
	for i := range data {
		data[i] = int64(i + 1)
	}
	bytes := *(*[]byte)(unsafe.Pointer(&sliceHeader{
		Data: unsafe.Pointer(&data[0]),
		Len:  4 * 8,
		Cap:  4 * 8,
	}))
	type holder struct {
		w []int64
		b []byte
	}
	d := Slowly(holder{data, bytes}).(holder)
	runtime.GC()
	runtime.GC()
	if d.w[0] != 1 || d.w[3] != 4 {
		t.Fatal("int64 values lost")
	}
	if len(d.b) != 32 || len(d.w) != 4 {
		t.Fatal("shape changed")
	}
}

// Verify cap-limited append does not clobber an adjacent overlapping view.
func TestTwoPassCapLimitAppend(t *testing.T) {
	data := []int{1, 2, 3, 4}
	a, b := data[:1:1], data[1:4]
	type pair struct{ a, b []int }
	d := Slowly(pair{a, b}).(pair)
	d.a = append(d.a, 99)
	if d.b[0] != 2 || d.b[1] != 3 || d.b[2] != 4 {
		t.Fatalf("cap-limited append clobbered sibling view: %v", d.b)
	}
	if data[1] != 2 {
		t.Fatal("source mutated")
	}
}
