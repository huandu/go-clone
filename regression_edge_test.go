// Copyright 2026 Huan Du. All rights reserved.
// Licensed under the MIT license that can be found in the LICENSE file.

package clone

import (
	"bytes"
	"reflect"
	"runtime"
	"sync"
	"testing"
	"unsafe"
)

// methodBuf carries methods through its embedded bytes.Buffer, which used to
// make reflect.StructOf panic when embedded anonymously in a wrapper struct.
type methodBuf struct {
	bytes.Buffer
}

type methodBufPtr *methodBuf

// TestWrapMethodBearingDefinedAndNestedPointers covers the Wrap regressions
// from #38, v1.7.6 and #41 together: defined pointer types, nil pointers,
// nested pointers and pointers to types with methods.
func TestWrapMethodBearingDefinedAndNestedPointers(t *testing.T) {
	original := &methodBuf{}
	original.WriteString("original")

	wrapped := Wrap(original).(*methodBuf)
	wrapped.WriteString(" changed")
	if original.String() != "original" || wrapped.String() != "original changed" {
		t.Fatal("Wrap of a pointer with methods did not produce an independent copy")
	}
	Undo(wrapped)
	if wrapped.String() != "original" || wrapped == original {
		t.Fatal("Undo did not restore the wrapped value")
	}
	if Unwrap(wrapped) != original {
		t.Fatal("Unwrap did not return the original pointer")
	}

	// Defined pointer types must keep their concrete type through Wrap.
	var defined methodBufPtr = original
	wDefined := Wrap(defined)
	got, ok := wDefined.(methodBufPtr)
	if !ok {
		t.Fatalf("Wrap(%T) returned %T", defined, wDefined)
	}
	if got == defined || (*methodBuf)(got).String() != "original" {
		t.Fatal("Wrap of a defined pointer type did not produce an independent copy")
	}
	(*methodBuf)(got).WriteString(" defined")
	if original.String() != "original" || (*methodBuf)(got).String() != "original defined" {
		t.Fatal("wrapped defined pointer shared state with the original")
	}
	Undo(got)
	if (*methodBuf)(got).String() != "original" || Unwrap(got) != defined {
		t.Fatal("Undo/Unwrap of a wrapped defined pointer failed")
	}

	// Nested pointers to a type with methods.
	pp := &original
	wPP := Wrap(&pp).(***methodBuf)
	***wPP = methodBuf{}
	(***wPP).WriteString("nested")
	if original.String() != "original" || Unwrap(wPP) != &pp {
		t.Fatal("Wrap of nested pointers lost the original")
	}

	// Nil typed and defined pointers must pass through unchanged.
	var nilBuf *methodBuf
	var nilDefined methodBufPtr
	if Wrap(nilBuf) != nilBuf || Wrap(nilDefined) != nilDefined {
		t.Fatal("Wrap of nil pointers should return the nil pointer unchanged")
	}
}

// TestAllocatorMultiLevelCacheIsolation checks that explicit MarkAsScalar
// registrations propagate through several allocator levels while computed
// struct caches and custom functions remain local to each allocator.
func TestAllocatorMultiLevelCacheIsolation(t *testing.T) {
	type item struct{ Data []byte }
	type box struct{ Item item }

	grandparent := FromHeap()
	parent := NewAllocator(nil, &AllocatorMethods{Parent: grandparent})
	child := NewAllocator(nil, &AllocatorMethods{Parent: parent})

	src := reflect.ValueOf(box{Item: item{Data: []byte{1}}})
	grandparent.Clone(src) // Populate computed caches in the grandparent.

	parent.SetCustomFunc(reflect.TypeOf(item{}), func(_ *Allocator, old, dst reflect.Value) {
		dst.Set(reflect.ValueOf(item{Data: []byte{2}}))
	})
	child.SetCustomFunc(reflect.TypeOf(item{}), func(_ *Allocator, old, dst reflect.Value) {
		dst.Set(reflect.ValueOf(item{Data: []byte{3}}))
	})

	for _, clone := range []func(reflect.Value) reflect.Value{child.Clone, child.CloneSlowly} {
		got := clone(src).Interface().(box)
		if got.Item.Data[0] != 3 {
			t.Errorf("child ignored its own custom function: got %d, want 3", got.Item.Data[0])
		}
	}
	for _, clone := range []func(reflect.Value) reflect.Value{parent.Clone, parent.CloneSlowly} {
		got := clone(src).Interface().(box)
		if got.Item.Data[0] != 2 {
			t.Errorf("parent used child's custom function: got %d, want 2", got.Item.Data[0])
		}
	}
	got := grandparent.Clone(src).Interface().(box)
	if got.Item.Data[0] != 1 {
		t.Errorf("grandparent used a descendant's custom function: got %d, want 1", got.Item.Data[0])
	}

	// Explicit scalar registrations are inherited across all levels.
	type scalarStruct struct{ Ptr *int }
	grandparent.MarkAsScalar(reflect.TypeOf(scalarStruct{}))
	scalarSrc := reflect.ValueOf(scalarStruct{Ptr: new(int)})
	if got := child.Clone(scalarSrc).Interface().(scalarStruct); got.Ptr != scalarSrc.Interface().(scalarStruct).Ptr {
		t.Error("child did not inherit MarkAsScalar from grandparent")
	}

	// A child's scalar registration must not leak into its parent.
	child.MarkAsScalar(reflect.TypeOf(item{}))
	if got := parent.Clone(src).Interface().(box); got.Item.Data[0] != 2 {
		t.Error("child's MarkAsScalar leaked into parent")
	}
}

type gcAliasNode struct {
	v    int
	next *gcAliasNode
}

type gcAliasHolder struct {
	a, b, c []*gcAliasNode
	raw     []byte
	any     interface{}
}

// TestTwoPassOverlappingViewsWithConcurrentGC stresses the two-pass slice
// alias path with overlapping pointer-bearing views, cap-limited views, raw
// byte aliases and cycles while GC runs continuously.
func TestTwoPassOverlappingViewsWithConcurrentGC(t *testing.T) {
	const rounds = 40
	const n = 24

	stop := make(chan struct{})
	var gcWG sync.WaitGroup
	gcWG.Add(1)
	go func() {
		defer gcWG.Done()
		for {
			select {
			case <-stop:
				return
			default:
				runtime.GC()
				runtime.Gosched()
			}
		}
	}()
	defer func() {
		close(stop)
		gcWG.Wait()
	}()

	for r := 0; r < rounds; r++ {
		func(r int) {
			data := make([]*gcAliasNode, n)
			for i := range data {
				data[i] = &gcAliasNode{v: r*1000 + i}
			}
			for i := range data {
				data[i].next = data[(i+1)%n]
			}

			src := gcAliasHolder{
				a: data[:1:1],
				b: data[1 : n-1],
				c: data[n-2:],
				raw: *(*[]byte)(unsafe.Pointer(&sliceHeader{
					Data: unsafe.Pointer(&data[0]),
					Len:  n * int(unsafe.Sizeof((*gcAliasNode)(nil))),
					Cap:  n * int(unsafe.Sizeof((*gcAliasNode)(nil))),
				})),
			}
			src.any = src.b

			d := Slowly(src).(gcAliasHolder)
			runtime.GC()

			if &d.a[0] == &data[0] || &d.b[0] == &data[1] {
				t.Fatalf("round %d: clone shares backing with source", r)
			}
			if d.a[0].v != r*1000 || d.c[0] != d.b[len(d.b)-1] || d.c[1].v != r*1000+n-1 {
				t.Fatalf("round %d: overlapping views lost aliasing", r)
			}
			for i := range d.b {
				if d.b[i] == nil || d.b[i].v != r*1000+i+1 {
					t.Fatalf("round %d: b[%d] lost after GC", r, i)
				}
			}
			if d.a[0].next != d.b[0] || d.c[len(d.c)-1].next != d.a[0] {
				t.Fatalf("round %d: cycle across views broken", r)
			}
			anySlice, ok := d.any.([]*gcAliasNode)
			if !ok || &anySlice[0] != &d.b[0] {
				t.Fatalf("round %d: interface-held slice lost its alias", r)
			}
			d.a = append(d.a, &gcAliasNode{v: -1})
			if d.b[0].v != r*1000+1 {
				t.Fatalf("round %d: cap-limited append clobbered sibling view", r)
			}
		}(r)
	}

	// Allocate garbage to reuse any memory freed from the source graphs.
	for i := 0; i < 5; i++ {
		runtime.GC()
		_ = make([]byte, 1<<16)
	}
}

type concurrentGCValue struct {
	ptrs  []unsafe.Pointer
	funcs []func() int
	buf   *methodBuf
	next  *concurrentGCValue
	views []*int
}

func newConcurrentGCValue(base int, cyclic bool) *concurrentGCValue {
	v := &concurrentGCValue{}
	for i := 0; i < 4; i++ {
		idx := i
		p := new(int)
		*p = base + idx
		v.ptrs = append(v.ptrs, unsafe.Pointer(p))
		v.funcs = append(v.funcs, func() int { return base + idx })
		v.views = append(v.views, p)
	}
	v.buf = &methodBuf{}
	v.buf.WriteString("base")
	if cyclic {
		v.next = v
	}
	return v
}

func checkConcurrentGCValue(t *testing.T, got *concurrentGCValue, base int, cyclic bool) {
	t.Helper()
	if len(got.ptrs) != 4 || len(got.funcs) != 4 || len(got.views) != 4 {
		t.Fatal("wrong cloned value lengths")
	}
	for i := 0; i < 4; i++ {
		ptrVal := *(*int)(got.ptrs[i])
		funcVal := got.funcs[i]()
		viewVal := *got.views[i]
		if ptrVal != base+i || funcVal != base+i || viewVal != base+i {
			t.Fatalf("element %d lost after GC: ptr=%d func=%d view=%d, want %d", i, ptrVal, funcVal, viewVal, base+i)
		}
	}
	if got.buf.String() != "base" {
		t.Fatal("wrapped buffer lost its content")
	}
	if cyclic && got.next != got {
		t.Fatal("cycle broken")
	}
	if !cyclic && got.next != nil {
		t.Fatal("acyclic value gained a cycle")
	}
}

// TestConcurrentCloneWrapAndUndoUnderGC runs Clone, Slowly, Wrap/Undo/Unwrap
// and allocator cloning concurrently on shared complex values while GC runs
// nonstop, checking that typed stores, write barriers and wrapper caches are
// safe under concurrent GC marking.
func TestConcurrentCloneWrapAndUndoUnderGC(t *testing.T) {
	acyclic := newConcurrentGCValue(1000, false)
	cyclic := newConcurrentGCValue(2000, true)
	a := FromHeap()

	stop := make(chan struct{})
	var gcWG sync.WaitGroup
	gcWG.Add(1)
	go func() {
		defer gcWG.Done()
		for {
			select {
			case <-stop:
				return
			default:
				runtime.GC()
				runtime.Gosched()
			}
		}
	}()
	defer func() {
		close(stop)
		gcWG.Wait()
	}()

	var wg sync.WaitGroup
	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				switch id {
				case 0:
					got := Clone(acyclic).(*concurrentGCValue)
					checkConcurrentGCValue(t, got, 1000, false)
				case 1:
					got := Slowly(cyclic).(*concurrentGCValue)
					checkConcurrentGCValue(t, got, 2000, true)
				case 2:
					wrapped := Wrap(acyclic).(*concurrentGCValue)
					checkConcurrentGCValue(t, wrapped, 1000, false)
					wrapped.buf.WriteString(" changed")
					Undo(wrapped)
					if Unwrap(wrapped) != acyclic {
						t.Error("Unwrap did not return the original pointer")
					}
				case 3:
					got := a.CloneSlowly(reflect.ValueOf(cyclic)).Interface().(*concurrentGCValue)
					checkConcurrentGCValue(t, got, 2000, true)
				}
			}
		}(worker)
	}
	wg.Wait()
	runtime.GC()
	checkConcurrentGCValue(t, acyclic, 1000, false)
	checkConcurrentGCValue(t, cyclic, 2000, true)
	if acyclic.buf.String() != "base" || cyclic.buf.String() != "base" {
		t.Fatal("source was mutated by a concurrent worker")
	}
}

func TestSlowlyIndirectFieldPointers(t *testing.T) {
	type target struct{ P *int }
	type holder struct {
		ref   **target
		box   *interface{}
		field target
	}

	t.Run("pointer", func(t *testing.T) {
		src := &holder{}
		src.field.P = new(int)
		ptr := &src.field
		src.ref = &ptr

		dst := Slowly(src).(*holder)
		if *dst.ref != &dst.field {
			t.Fatal("indirect pointer does not refer to the cloned field")
		}
	})

	t.Run("interface", func(t *testing.T) {
		src := &holder{}
		src.field.P = new(int)
		var box interface{} = &src.field
		src.box = &box

		dst := Slowly(src).(*holder)
		if *dst.box != &dst.field {
			t.Fatal("boxed pointer does not refer to the cloned field")
		}
	})
}
