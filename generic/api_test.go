// Copyright 2022 Huan Du. All rights reserved.
// Licensed under the MIT license that can be found in the LICENSE file.

package clone

import (
	"reflect"
	"testing"

	"github.com/huandu/go-assert"
)

type MyType struct {
	Foo int
	bar string
}

func TestGenericAPI(t *testing.T) {
	a := assert.New(t)
	original := &MyType{
		Foo: 123,
		bar: "player",
	}

	var v *MyType = Clone(original)
	a.Equal(v, original)

	v = Slowly(original)
	a.Equal(v, original)

	v = Wrap(original)
	a.Equal(v, original)
	a.Assert(Unwrap(v) == original)

	v.Foo = 777
	a.Equal(Unwrap(v).Foo, original.Foo)

	Undo(v)
	a.Equal(v, original)
}

type MyPointer struct {
	Foo *int
	P   *MyPointer
}

func TestMarkAsAPI(t *testing.T) {
	a := assert.New(t)
	MarkAsScalar(reflect.TypeOf(MyPointer{}))
	MarkAsOpaquePointer(reflect.TypeOf(&MyPointer{}))

	n := 0
	original := MyPointer{
		Foo: &n,
	}
	original.P = &original

	v := Clone(original)
	a.Assert(v.Foo == original.Foo)
	a.Assert(v.P == &original)
}

func TestWrapDefinedPointer(t *testing.T) {
	type intPtr *int
	var original intPtr = new(int)
	wrapped := Wrap(original)
	if wrapped == nil || wrapped == original || Unwrap(wrapped) != original {
		t.Fatal("expected a distinct wrapper that unwraps to the original pointer")
	}
}

func TestNilInterface(t *testing.T) {
	for name, f := range map[string]func(any) any{
		"Clone":  Clone[any],
		"Slowly": Slowly[any],
		"Wrap":   Wrap[any],
		"Unwrap": Unwrap[any],
	} {
		t.Run(name, func(t *testing.T) {
			if got := f(nil); got != nil {
				t.Fatalf("got %#v, want nil", got)
			}
			var ptr *MyType
			if got := f(ptr); got != ptr {
				t.Fatalf("got %#v, want a nil *MyType", got)
			}
		})
	}
}
