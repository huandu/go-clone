// Copyright 2023 Huan Du. All rights reserved.
// Licensed under the MIT license that can be found in the LICENSE file.

package clone

import (
	"reflect"
	"testing"
	"unsafe"

	"github.com/huandu/go-assert"
)

func TestAllocatorClone(t *testing.T) {
	a := assert.New(t)
	cnt := 0
	allocator := NewAllocator(nil, &AllocatorMethods{
		New: func(pool unsafe.Pointer, t reflect.Type) reflect.Value {
			cnt++
			return heapNew(pool, t)
		},
	})

	type dataNode struct {
		Data int
		Next *dataNode
	}
	data := &dataNode{
		Data: 1,
		Next: &dataNode{
			Data: 2,
		},
	}
	cloned := allocator.Clone(reflect.ValueOf(data)).Interface().(*dataNode)
	a.Equal(data, cloned)

	// Should allocate following value.
	//     - allocator
	//     - data
	//     - data.Next
	a.Equal(cnt, 3)
}

func TestAllocatorCloneSlowly(t *testing.T) {
	a := assert.New(t)
	cnt := 0
	allocator := NewAllocator(nil, &AllocatorMethods{
		New: func(pool unsafe.Pointer, t reflect.Type) reflect.Value {
			cnt++
			return heapNew(pool, t)
		},
	})

	type dataNode struct {
		Data int
		Next *dataNode
	}

	// data is a cycle linked list.
	data := &dataNode{
		Data: 1,
		Next: &dataNode{
			Data: 2,
			Next: &dataNode{
				Data: 3,
			},
		},
	}
	data.Next.Next.Next = data

	cloned := allocator.CloneSlowly(reflect.ValueOf(data)).Interface().(*dataNode)

	a.Equal(data.Data, cloned.Data)
	a.Equal(data.Next.Data, cloned.Next.Data)
	a.Equal(data.Next.Next.Data, cloned.Next.Next.Data)
	a.Equal(data.Next.Next.Next.Data, cloned.Next.Next.Next.Data)
	a.Equal(data.Next.Next.Next.Next.Data, cloned.Next.Next.Next.Next.Data)
	a.Assert(cloned.Next.Next.Next == cloned)

	// Should allocate following value.
	//     - allocator
	//     - data
	//     - data.Next
	//     - data.Next.Next
	a.Equal(cnt, 4)
}

func TestAllocatorCloneSlowlyOverlappingSlices(t *testing.T) {
	type windows struct {
		Left, Right []int
	}

	data := []int{1, 2, 3}
	src := windows{data[:2:2], data[1:]}
	check := func(t *testing.T, got windows) {
		t.Helper()
		if cap(got.Left) != 2 || cap(got.Right) != 2 {
			t.Fatal("slice capacity changed")
		}
		got.Left[1] = 10
		if got.Right[0] != 10 || src.Right[0] != 2 {
			t.Fatal("overlap must be shared only within the clone")
		}
	}

	t.Run("direct", func(t *testing.T) {
		a := NewAllocator(nil, nil)
		check(t, a.CloneSlowly(reflect.ValueOf(src)).Interface().(windows))
	})

	t.Run("custom function", func(t *testing.T) {
		a := NewAllocator(nil, nil)
		calls := 0
		a.SetCustomFunc(reflect.TypeOf(src), func(a *Allocator, old, dst reflect.Value) {
			calls++
			if calls > 1 {
				t.Fatal("CloneSlowly re-entered the custom function")
			}
			dst.Set(a.CloneSlowly(old))
		})
		check(t, MakeCloner(a).CloneSlowly(src).(windows))
		if calls != 1 {
			t.Fatal("custom function was skipped")
		}
	})
}

func TestSetCustomFuncRemovePointer(t *testing.T) {
	type item struct{ N int }
	typ := reflect.TypeOf((*item)(nil))
	parent := FromHeap()
	parent.SetCustomFunc(typ, func(_ *Allocator, old, dst reflect.Value) {
		dst.Set(reflect.ValueOf(item{N: 2}))
	})

	// Use a fresh child each time so neither clone uses cached struct metadata.
	clone := func() int {
		child := NewAllocator(nil, &AllocatorMethods{Parent: parent})
		return MakeCloner(child).Clone(&item{N: 1}).(*item).N
	}
	if got := clone(); got != 2 {
		t.Fatalf("before removal: got %d, want 2", got)
	}
	parent.SetCustomFunc(typ, nil)
	if got := clone(); got != 1 {
		t.Fatalf("after removal: got %d, want 1", got)
	}
}

func TestSetCustomFuncNilType(t *testing.T) {
	type item struct{ N int }

	a := FromHeap()
	a.SetCustomFunc(nil, func(_ *Allocator, old, dst reflect.Value) {
		dst.Set(reflect.ValueOf(item{N: 2}))
	})
	a.SetCustomFunc(nil, nil)

	if got := MakeCloner(a).Clone(&item{N: 1}).(*item).N; got != 1 {
		t.Fatalf("nil type should be ignored, got %d, want 1", got)
	}
}
