// Copyright 2019 Huan Du. All rights reserved.
// Licensed under the MIT license that can be found in the LICENSE file.

package clone

import (
	"bytes"
	"testing"

	"github.com/huandu/go-assert"
)

type testType struct {
	Foo    string
	Bar    map[string]interface{}
	Player []float64
}

type testSimple struct {
	Foo int
	Bar string
}

func TestWrap(t *testing.T) {
	a := assert.New(t)
	a.Equal(Wrap(nil), nil)
	var ptr *testType
	a.Assert(Wrap(ptr) == ptr)

	orig := &testType{
		Foo: "abcd",
		Bar: map[string]interface{}{
			"def": 123,
			"ghi": 78.9,
		},
		Player: []float64{
			12.3, 45.6, -78.9,
		},
	}
	wrapped := Wrap(orig).(*testType)
	a.Use(&orig, &wrapped)

	a.Equal(orig, wrapped)
	a.Equal(Wrap(wrapped), wrapped)

	wrapped.Foo = "xyz"
	wrapped.Bar["ghi"] = 98.7
	wrapped.Player[1] = 65.4

	a.Equal(orig.Foo, "abcd")
	a.Equal(orig.Bar["ghi"], 78.9)
	a.Equal(orig.Player[1], 45.6)

	actual := Unwrap(wrapped).(*testType)
	a.Assert(orig == actual)
}

func TestWrapDefinedPointer(t *testing.T) {
	type intPtr *int
	n := 42
	var original intPtr = &n
	result := Wrap(original)
	wrapped, ok := result.(intPtr)
	if !ok {
		t.Fatalf("Wrap returned %T, want %T", result, original)
	}
	if wrapped == nil || wrapped == original || *wrapped != n {
		t.Fatal("Wrap did not return an independent copy")
	}
	*wrapped = 0
	Undo(wrapped)
	if *wrapped != 42 || Unwrap(wrapped) != original {
		t.Fatal("Undo or Unwrap lost the original value")
	}
}

func TestWrapScalarPtr(t *testing.T) {
	a := assert.New(t)
	i := 123
	c := &i
	v := Wrap(c).(*int)
	orig := Unwrap(v).(*int)
	a.Use(&a, &i, &c, &v)

	a.Assert(*v == *c)
	a.Assert(orig == c)
}

func TestWrapNonePtr(t *testing.T) {
	a := assert.New(t)
	cases := []interface{}{
		123, nil, "abcd", []string{"ghi"}, map[string]int{"xyz": 123},
	}

	for _, c := range cases {
		v := Wrap(c)
		a.Equal(c, v)
	}
}

func TestUnwrapValueWhichIsNotWrapped(t *testing.T) {
	a := assert.New(t)
	s := &testType{
		Foo: "abcd",
		Bar: map[string]interface{}{
			"def": 123,
			"ghi": 78.9,
		},
		Player: []float64{
			12.3, 45.6, -78.9,
		},
	}
	v := Unwrap(s).(*testType)
	v.Foo = "xyz"

	a.Equal(s, v)
}

func TestUnwrapPlainValueWhichIsNotWrapped(t *testing.T) {
	a := assert.New(t)
	i := 0
	cases := []interface{}{
		123, "abc", nil, &i,
	}

	for _, c := range cases {
		v := Unwrap(c)

		a.Equal(c, v)

		old := c
		Undo(c)

		a.Equal(c, old)
	}
}

func TestUndo(t *testing.T) {
	a := assert.New(t)
	orig := &testType{
		Foo: "abcd",
		Bar: map[string]interface{}{
			"def": 123,
			"ghi": 78.9,
		},
		Player: []float64{
			12.3, 45.6, -78.9,
		},
	}
	wrapped := Wrap(orig).(*testType)
	a.Use(&orig, &wrapped)

	wrapped.Foo = "xyz"
	wrapped.Bar["ghi"] = 98.7
	wrapped.Player[1] = 65.4

	a.Equal(orig.Foo, "abcd")
	a.Equal(orig.Bar["ghi"], 78.9)
	a.Equal(orig.Player[1], 45.6)

	Undo(wrapped)
	a.Equal(orig, wrapped)
}

func TestWrapPointerWithMethods(t *testing.T) {
	original := bytes.NewBufferString("original")
	wrapped := Wrap(&original).(**bytes.Buffer)
	(*wrapped).WriteString(" changed")
	if original.String() != "original" || (*wrapped).String() != "original changed" {
		t.Fatal("wrapped buffer is not an independent copy")
	}
	Undo(wrapped)
	if (*wrapped).String() != "original" || *wrapped == original {
		t.Fatal("Undo did not restore an independent copy")
	}
	if Unwrap(wrapped) != &original {
		t.Fatal("Unwrap did not return the original pointer")
	}
}

func TestWrapNestedPointers(t *testing.T) {
	n := 1
	p := &n
	pp := &p
	wrapped := Wrap(&pp).(***int)
	***wrapped = 2
	if n != 1 || Unwrap(wrapped) != &pp {
		t.Fatal("wrapping nested pointers did not preserve the original")
	}
}
