// Copyright 2019 Huan Du. All rights reserved.
// Licensed under the MIT license that can be found in the LICENSE file.

// Package clone provides functions to deep clone any Go data.
// It also provides a wrapper to protect a pointer from any unexpected mutation.
package clone

import (
	"fmt"
	"reflect"
	"unsafe"
)

var heapCloneState = &cloneState{
	allocator: defaultAllocator,
}
var cloner = MakeCloner(defaultAllocator)

// Clone recursively deep clone v to a new value in heap.
// It assumes that there is no pointer cycle in v,
// e.g. v has a pointer points to v itself.
// If there is a pointer cycle, use Slowly instead.
//
// Clone allocates memory and deeply copies values inside v in depth-first sequence.
// There are a few special rules for following types.
//
//   - Scalar types: all number-like types are copied by value.
//   - func: Copied by value as func is an opaque pointer at runtime.
//   - string: Copied by value as string is immutable by design.
//   - unsafe.Pointer: Copied by value as we don't know what's in it.
//   - chan: A new empty chan is created as we cannot read data inside the old chan.
//
// Unlike many other packages, Clone is able to clone unexported fields of any struct.
// Use this feature wisely.
func Clone(v interface{}) interface{} {
	return cloner.Clone(v)
}

func clone(allocator *Allocator, v interface{}) interface{} {
	if v == nil {
		return nil
	}

	val := reflect.ValueOf(v)
	cloned := allocator.clone(val, false)
	return cloned.Interface()
}

// Slowly recursively deep clone v to a new value in heap.
// It marks all cloned values internally, thus it can clone v with cycle pointer.
//
// Slowly preserves backing-array sharing between overlapping slice views that
// have compatible element types: cloning s[:1] and s[:1:1] (or s[:3] and s[1:])
// yields views into one cloned backing array with their original len and cap
// intact, just as two pointers to one object clone into one shared object.
// Views whose element types are not compatible (different element size or
// incompatible GC pointer layouts) are treated as unrelated memory regions and
// cloned into separate backing arrays.
//
// It performs a read-only scan before cloning to plan the merged backing
// arrays, so it is slower than Clone and is intended for cases where cycle
// pointers or slice aliasing matter. Otherwise Slowly works the same as Clone.
// See Clone doc for more details.
func Slowly(v interface{}) interface{} {
	return cloner.CloneSlowly(v)
}

func cloneSlowly(allocator *Allocator, v interface{}) interface{} {
	if v == nil {
		return nil
	}

	val := reflect.ValueOf(v)
	cloned := allocator.cloneSlowly(val, false)
	return cloned.Interface()
}

type cloneState struct {
	allocator *Allocator
	visited   visitMap
	invalid   invalidPointers

	// referencedFields holds the field addresses (as visit keys) that some
	// pointer in the graph refers to. Only these fields need their final
	// destination address registered in visited/invalid during copyStruct.
	referencedFields map[visit]struct{}

	// pendingSlices holds pre-allocated slice headers whose elements have not
	// been cloned yet. It is only used by the two-pass slice alias clone.
	pendingSlices map[visit]reflect.Value

	// The value that should not be cloned by custom func.
	// It's useful to avoid infinite loop when custom func calls allocator.Clone().
	skipCustomFuncValue reflect.Value
}

// visit identifies a node during cloning. For slices, extra is len and cap is
// cap; both are packed into a single uint64 field "bounds" to keep the struct
// at 32 bytes (the same size as before cap was tracked), which matters because
// it is the key of several hot maps.
type visit struct {
	p      uintptr
	bounds uint64 // (cap << 32) | len for slices; 0 otherwise
	t      reflect.Type
}

func makeSliceVisit(p uintptr, length, cap int, t reflect.Type) visit {
	return visit{p: p, bounds: uint64(uint32(cap))<<32 | uint64(uint32(length)), t: t}
}

func makeMapVisit(v reflect.Value) visit {
	t := v.Type()
	// Converting between map types with the same underlying type shares the
	// map. Use the unnamed type to recognize all views of that map.
	if t.Name() != "" {
		t = reflect.MapOf(t.Key(), t.Elem())
	}
	return visit{p: v.Pointer(), t: t}
}

// normalizePtrType maps a defined pointer type (e.g. type P *T) to its unnamed
// equivalent (*T). Go allows converting between them without copying the
// pointee, so all views of one pointer must share the same visit key.
func normalizePtrType(t reflect.Type) reflect.Type {
	if t.Name() != "" {
		return reflect.PtrTo(t.Elem())
	}
	return t
}

func makePtrVisit(v reflect.Value) visit {
	return visit{p: v.Pointer(), t: normalizePtrType(v.Type())}
}

type visitMap map[visit]reflect.Value

// invalidPointers maps each temporary destination back to its source field.
// Only visited holds the final destination once all enclosing structs are cloned.
type invalidPointers map[visit]visit

func (state *cloneState) clone(v reflect.Value) reflect.Value {
	if state.allocator.isScalar(v.Kind()) {
		return copyScalarValue(v)
	}

	switch v.Kind() {
	case reflect.Array:
		return state.cloneArray(v)
	case reflect.Chan:
		return state.allocator.MakeChan(v.Type(), v.Cap())
	case reflect.Interface:
		return state.cloneInterface(v)
	case reflect.Map:
		return state.cloneMap(v)
	case reflect.Ptr:
		return state.clonePtr(v)
	case reflect.Slice:
		return state.cloneSlice(v)
	case reflect.Struct:
		return state.cloneStruct(v)
	case reflect.String:
		return state.cloneString(v)
	default:
		panic(fmt.Errorf("go-clone: <bug> unsupported type `%v`", v.Type()))
	}
}

func (state *cloneState) cloneArray(v reflect.Value) reflect.Value {
	dst := state.allocator.New(v.Type())
	state.copyArray(v, dst)
	return dst.Elem()
}

func (state *cloneState) copyArray(src, nv reflect.Value) {
	p := unsafe.Pointer(nv.Pointer()) // dst must be a Ptr.
	dst := nv.Elem()
	num := src.Len()

	if state.allocator.isScalar(src.Type().Elem().Kind()) {
		shadowCopy(src, p)
		return
	}

	for i := 0; i < num; i++ {
		elem := src.Index(i)
		if elem.Kind() == reflect.Struct && state.allocator.loadStructType(elem.Type()).fn == nil {
			// Clone struct elements in place so any pointers into their fields
			// refer to the final destination rather than a temporary copy.
			state.copyStruct(elem, reflect.NewAt(elem.Type(), unsafe.Pointer(dst.Index(i).UnsafeAddr())))
		} else {
			dst.Index(i).Set(state.clone(elem))
		}
	}
}

func (state *cloneState) cloneInterface(v reflect.Value) reflect.Value {
	if v.IsNil() {
		return reflect.Zero(v.Type())
	}

	t := v.Type()
	elem := v.Elem()
	return state.clone(elem).Convert(elem.Type()).Convert(t)
}

func (state *cloneState) cloneMap(v reflect.Value) reflect.Value {
	if v.IsNil() {
		return reflect.Zero(v.Type())
	}

	t := v.Type()

	var vst visit
	if state.visited != nil {
		vst = makeMapVisit(v)
		if val, ok := state.visited[vst]; ok {
			if val.Type() != t {
				return val.Convert(t)
			}
			return val
		}
	}

	nv := state.allocator.MakeMap(t, v.Len())

	if state.visited != nil {
		state.visited[vst] = nv
	}

	for iter := mapIter(v); iter.Next(); {
		key := state.clone(iter.Key())
		value := state.clone(iter.Value())
		nv.SetMapIndex(key, value)
	}

	return nv
}

func (state *cloneState) clonePtr(v reflect.Value) reflect.Value {
	if v.IsNil() {
		return reflect.Zero(v.Type())
	}

	t := v.Type()

	if state.allocator.isOpaquePointer(t) {
		if v.CanInterface() {
			return v
		}

		ptr := state.allocator.New(t)
		p := unsafe.Pointer(ptr.Pointer())
		shadowCopy(v, p)
		return ptr.Elem()
	}

	if state.visited != nil {
		vst := makePtrVisit(v)

		if val, ok := state.visited[vst]; ok {
			return val.Convert(t)
		}
	}

	src := v.Elem()
	elemType := src.Type()
	elemKind := src.Kind()
	nv := state.allocator.New(elemType)

	if state.visited != nil {
		vst := makePtrVisit(v)
		state.visited[vst] = nv
	}

	switch elemKind {
	case reflect.Struct:
		state.copyStruct(src, nv)
	case reflect.Array:
		state.copyArray(src, nv)
	default:
		nv.Elem().Set(state.clone(src))
	}

	// If this pointer is the address of a struct field and it's a cycle pointer,
	// it may be updated.
	if state.visited != nil {
		vst := makePtrVisit(v)
		nv = state.visited[vst]
	}

	return nv.Convert(t)
}

func (state *cloneState) cloneSlice(v reflect.Value) reflect.Value {
	if v.IsNil() {
		return reflect.Zero(v.Type())
	}

	t := v.Type()
	num := v.Len()
	c := v.Cap()
	vst := makeSliceVisit(v.Pointer(), num, c, t)

	if state.visited != nil {
		if val, ok := state.visited[vst]; ok {
			if _, pending := state.pendingSlices[vst]; !pending {
				return val
			}
		}
	}

	var nv reflect.Value
	if state.pendingSlices != nil {
		nv = state.pendingSlices[vst]
		delete(state.pendingSlices, vst)
	}

	if !nv.IsValid() {
		nv = state.allocator.MakeSlice(t, num, c)
	}

	if state.visited != nil {
		state.visited[vst] = nv
	}

	// For scalar slice, copy underlying values directly.
	if et := t.Elem(); state.allocator.isScalar(et.Kind()) {
		if hasPointers(et) {
			// Elements like string, func or unsafe.Pointer need typed stores.
			reflect.Copy(nv, readable(v))
		} else {
			// Plain data needs no write barrier. A raw copy also avoids
			// the allocations readable makes for unexported slices.
			dst := unsafe.Pointer(nv.Pointer())
			src := unsafe.Pointer(v.Pointer())
			copyBytes(dst, src, uintptr(num)*et.Size())
		}
	} else if state.referencedFields != nil && et.Kind() == reflect.Struct && state.allocator.loadStructType(et).fn == nil {
		// Register field addresses in the final backing array, not in a
		// temporary struct. Custom clone functions still need a zero value.
		for i := 0; i < num; i++ {
			state.copyStruct(v.Index(i), nv.Index(i).Addr())
		}
	} else {
		for i := 0; i < num; i++ {
			nv.Index(i).Set(state.clone(v.Index(i)))
		}
	}

	return nv
}

func (state *cloneState) cloneStruct(v reflect.Value) reflect.Value {
	t := v.Type()
	nv := state.allocator.New(t)
	state.copyStruct(v, nv)
	return nv.Elem()
}

var typeOfByteSlice = reflect.TypeOf([]byte(nil))

func (state *cloneState) cloneString(v reflect.Value) reflect.Value {
	t := v.Type()
	l := v.Len()
	data := state.allocator.MakeSlice(typeOfByteSlice, l, l)

	// The v is an unexported struct field.
	if !v.CanInterface() {
		v = reflect.ValueOf(v.String())
	}

	reflect.Copy(data, v)

	nv := state.allocator.New(t)
	slice := data.Interface().([]byte)
	*(*stringHeader)(unsafe.Pointer(nv.Pointer())) = *(*stringHeader)(unsafe.Pointer(&slice))

	return nv.Elem()
}

// walkFieldAddrs visits all fields copied in one struct assignment. Nested
// structs that need deep copying are visited by their own scan and copy calls.
func (a *Allocator) walkFieldAddrs(v reflect.Value, st structType, fn func(visit)) {
	if !v.CanAddr() {
		return
	}
	for i := 0; i < v.NumField(); i++ {
		fn(makePtrVisit(v.Field(i).Addr()))
	}
	for _, i := range st.shadowStructFields {
		field := v.Field(i)
		if field.Kind() == reflect.Array {
			elem := a.loadStructType(field.Type().Elem())
			for j := 0; j < field.Len(); j++ {
				a.walkFieldAddrs(field.Index(j), elem, fn)
			}
		} else {
			a.walkFieldAddrs(field, a.loadStructType(field.Type()), fn)
		}
	}
}

func (state *cloneState) copyStruct(src, nv reflect.Value) {
	t := src.Type()
	st := state.allocator.loadStructType(t)
	ptr := unsafe.Pointer(nv.Pointer())

	if st.Init(state.allocator, src, nv, state.skipCustomFuncValue == src) {
		// Even a struct copied by value can have a field referenced elsewhere.
		if st.fn != nil || state.referencedFields == nil {
			return
		}
	}

	for _, pf := range st.ZeroFields {
		p := unsafe.Pointer(uintptr(ptr) + pf.Offset)

		// Without pointers there is no write barrier to run, so clear in place.
		// This also avoids reflect.Zero, which allocates for fields over 1 KiB.
		if !pf.HasPointers {
			clearBytes(p, pf.Size)
			continue
		}

		shadowCopy(reflect.Zero(nv.Elem().Field(pf.Index).Type()), p)
	}

	// Register the final address of every field that is referenced by a pointer
	// in the graph. This includes scalar-like fields skipped by PointerFields;
	// pointers to such fields would otherwise clone the pointee separately.
	//
	// See https://github.com/huandu/go-clone/issues/3.
	if state.referencedFields != nil && state.visited != nil {
		state.allocator.walkFieldAddrs(src, st, func(vst visit) {
			if _, ok := state.referencedFields[vst]; !ok {
				return
			}

			offset := vst.p - src.UnsafeAddr()
			dstField := reflect.NewAt(vst.t.Elem(), unsafe.Pointer(uintptr(ptr)+offset))

			// An enclosing struct may itself be a temporary copy. Resolve
			// earlier pointers through the source field after cloning finishes.
			if val, ok := state.visited[vst]; ok && val.Pointer() != dstField.Pointer() {
				state.invalid[makePtrVisit(val)] = vst
			}

			state.visited[vst] = dstField
		})
	}

	for _, pf := range st.PointerFields {
		i := int(pf.Index)
		p := unsafe.Pointer(uintptr(ptr) + pf.Offset)
		field := src.Field(i)

		switch {
		case field.Kind() == reflect.Struct && state.allocator.loadStructType(field.Type()).fn == nil:
			// Clone nested structs in place so that field addresses registered
			// by their copyStruct refer to the final destination, not a copy.
			// Custom clone functions assume a freshly zeroed destination, so
			// structs with a custom func still go through cloneStruct.
			state.copyStruct(field, reflect.NewAt(field.Type(), p))
		case field.Kind() == reflect.Array && !state.allocator.isScalar(field.Type().Elem().Kind()):
			state.copyArray(field, reflect.NewAt(field.Type(), p))
		default:
			v := state.clone(field)
			shadowCopy(v, p)
		}
	}
}

// readable exposes private fields for typed reflect stores.
func readable(v reflect.Value) reflect.Value {
	if v.CanInterface() {
		return v
	}
	if v.CanAddr() {
		return reflect.NewAt(v.Type(), unsafe.Pointer(v.UnsafeAddr())).Elem()
	}
	return forceClearROFlag(v)
}

func shadowCopy(src reflect.Value, p unsafe.Pointer) {
	reflect.NewAt(src.Type(), p).Elem().Set(readable(src))
}

// fix traverses v to update all pointer values in state.invalid.
func (state *cloneState) fix(v reflect.Value) {
	if state == nil || len(state.invalid) == 0 {
		return
	}

	fix := &fixState{
		allocator: state.allocator,
		fixed:     fixMap{},
		invalid:   state.invalid,
		visited:   state.visited,
	}
	fix.fix(v)
}

type fixState struct {
	allocator *Allocator
	fixed     fixMap
	invalid   invalidPointers
	visited   visitMap
}

type fixMap map[visit]struct{}

func (fix *fixState) replacement(vst visit) (reflect.Value, bool) {
	src, ok := fix.invalid[vst]
	if !ok {
		return reflect.Value{}, false
	}
	return fix.visited[src], true
}

func (fix *fixState) new(t reflect.Type) reflect.Value {
	return fix.allocator.New(t)
}

func (fix *fixState) fix(v reflect.Value) (copied reflect.Value, changed int) {
	if fix.allocator.isScalar(v.Kind()) {
		return
	}

	switch v.Kind() {
	case reflect.Array:
		return fix.fixArray(v)
	case reflect.Chan:
		// Do nothing.
		return
	case reflect.Interface:
		return fix.fixInterface(v)
	case reflect.Map:
		return fix.fixMap(v)
	case reflect.Ptr:
		return fix.fixPtr(v)
	case reflect.Slice:
		return fix.fixSlice(v)
	case reflect.Struct:
		return fix.fixStruct(v)
	case reflect.String:
		// Do nothing.
		return
	default:
		panic(fmt.Errorf("go-clone: <bug> unsupported type `%v`", v.Type()))
	}
}

func (fix *fixState) fixArray(v reflect.Value) (copied reflect.Value, changed int) {
	t := v.Type()
	et := t.Elem()
	kind := et.Kind()

	if fix.allocator.isScalar(kind) {
		return
	}

	l := v.Len()

	for i := 0; i < l; i++ {
		elem := v.Index(i)

		if kind == reflect.Ptr {
			vst := visit{
				p: elem.Pointer(),
				t: normalizePtrType(et),
			}

			if nv, ok := fix.replacement(vst); ok {
				// If elem cannot be set, v must be copied to make it settable.
				// Don't do it unless there is no other choices.
				if !elem.CanSet() {
					copied = fix.new(t).Elem()
					shadowCopy(v, unsafe.Pointer(copied.Addr().Pointer()))
					_, changed = fix.fixArray(copied)
					return
				}

				elem.Set(nv.Convert(et))
				changed++
				continue
			}
		}

		fixed, c := fix.fix(elem)
		changed += c

		if fixed.IsValid() {
			// If elem cannot be set, v must be copied to make it settable.
			// Don't do it unless there is no other choices.
			if !elem.CanSet() {
				copied = fix.new(t).Elem()
				shadowCopy(v, unsafe.Pointer(copied.Addr().Pointer()))
				_, changed = fix.fixArray(copied)
				return
			}

			elem.Set(fixed)
		}
	}

	return
}

func (fix *fixState) fixInterface(v reflect.Value) (copied reflect.Value, changed int) {
	if v.IsNil() {
		return
	}

	// Let fixPtr restore the dynamic pointer type before boxing it in the interface.
	copied, changed = fix.fix(v.Elem())

	if copied.IsValid() {
		copied = copied.Convert(v.Type())
	}

	return
}

func (fix *fixState) fixMap(v reflect.Value) (copied reflect.Value, changed int) {
	if v.IsNil() {
		return
	}

	t := v.Type()
	vst := makeMapVisit(v)

	if _, ok := fix.fixed[vst]; ok {
		return
	}

	fix.fixed[vst] = struct{}{}

	kt := t.Key()
	et := t.Elem()
	keyKind := kt.Kind()
	elemKind := et.Kind()

	if isScalar := fix.allocator.isScalar; isScalar(keyKind) && isScalar(elemKind) {
		return
	}

	invalidKeys := map[reflect.Value][2]reflect.Value{}

	for iter := mapIter(v); iter.Next(); {
		key := iter.Key()
		elem := iter.Value()
		var fixed reflect.Value
		c := 0

		if elemKind == reflect.Ptr {
			vst := visit{
				p: elem.Pointer(),
				t: normalizePtrType(et),
			}

			if nv, ok := fix.replacement(vst); ok {
				fixed = nv.Convert(et)
				c++
			} else {
				fixed, c = fix.fixPtr(elem)
			}
		} else {
			fixed, c = fix.fix(elem)
		}

		changed += c
		c = 0

		if fixed.IsValid() {
			v = forceSetMapIndex(v, key, fixed)
			elem = fixed
			fixed = reflect.Value{}
		}

		if keyKind == reflect.Ptr {
			vst := visit{
				p: key.Pointer(),
				t: normalizePtrType(kt),
			}

			if nv, ok := fix.replacement(vst); ok {
				fixed = nv.Convert(kt)
				c++
			} else {
				fixed, c = fix.fixPtr(key)
			}
		} else {
			fixed, c = fix.fix(key)
		}

		changed += c

		// Key cannot be changed immediately inside map range iteration.
		// Do it later.
		if fixed.IsValid() {
			invalidKeys[key] = [2]reflect.Value{fixed, elem}
		}
	}

	for key, kv := range invalidKeys {
		v = forceSetMapIndex(v, key, reflect.Value{})
		v = forceSetMapIndex(v, kv[0], kv[1])
	}

	return
}

func forceSetMapIndex(v, key, elem reflect.Value) (nv reflect.Value) {
	nv = v

	if !v.CanInterface() {
		nv = forceClearROFlag(v)
	}

	if !key.CanInterface() {
		key = forceClearROFlag(key)
	}

	if elem.IsValid() && !elem.CanInterface() {
		elem = forceClearROFlag(elem)
	}

	nv.SetMapIndex(key, elem)
	return
}

func (fix *fixState) fixPtr(v reflect.Value) (copied reflect.Value, changed int) {
	if v.IsNil() {
		return
	}

	vst := makePtrVisit(v)

	if nv, ok := fix.replacement(vst); ok {
		return nv.Convert(v.Type()), 1
	}

	if _, ok := fix.fixed[vst]; ok {
		return
	}

	fix.fixed[vst] = struct{}{}

	fixed, changed := fix.fix(v.Elem())
	if fixed.IsValid() {
		shadowCopy(fixed, unsafe.Pointer(v.Pointer()))
	}
	return
}

func (fix *fixState) fixSlice(v reflect.Value) (copied reflect.Value, changed int) {
	if v.IsNil() {
		return
	}

	t := v.Type()
	et := t.Elem()
	kind := et.Kind()

	if fix.allocator.isScalar(kind) {
		return
	}

	l := v.Len()
	p := unsafe.Pointer(v.Pointer())
	vst := makeSliceVisit(uintptr(p), l, 0, t)

	if _, ok := fix.fixed[vst]; ok {
		return
	}

	fix.fixed[vst] = struct{}{}

	for i := 0; i < l; i++ {
		elem := v.Index(i)
		var fixed reflect.Value
		c := 0

		if kind == reflect.Ptr {
			vst := visit{
				p: elem.Pointer(),
				t: normalizePtrType(et),
			}

			if nv, ok := fix.replacement(vst); ok {
				fixed = nv.Convert(et)
			} else {
				fixed, c = fix.fixPtr(elem)
			}
		} else {
			fixed, c = fix.fix(elem)
		}

		changed += c

		if fixed.IsValid() {
			sz := et.Size()
			elemPtr := unsafe.Pointer(uintptr(p) + sz*uintptr(i))
			shadowCopy(fixed, elemPtr)
		}
	}

	return
}

func (fix *fixState) fixStruct(v reflect.Value) (copied reflect.Value, changed int) {
	t := v.Type()
	st := fix.allocator.loadStructType(t)

	if len(st.PointerFields) == 0 {
		return
	}

	for _, pf := range st.PointerFields {
		i := int(pf.Index)
		field := v.Field(i)

		ft := field.Type()

		if ft.Kind() == reflect.Ptr {
			vst := visit{
				p: field.Pointer(),
				t: normalizePtrType(ft),
			}

			if nv, ok := fix.replacement(vst); ok {
				// If v is not addressable, a new struct must be allocated.
				// Don't do it unless there is no other choices.
				if !v.CanAddr() {
					copied = fix.new(t).Elem()
					shadowCopy(v, unsafe.Pointer(copied.Addr().Pointer()))
					_, changed = fix.fixStruct(copied)
					return
				}

				ptr := unsafe.Pointer(v.Addr().Pointer())
				p := unsafe.Pointer(uintptr(ptr) + pf.Offset)
				shadowCopy(nv.Convert(ft), p)
				continue
			}
		}

		fixed, c := fix.fix(field)
		changed += c

		if fixed.IsValid() {
			// If v is not addressable, a new struct must be allocated.
			// Don't do it unless there is no other choices.
			if !v.CanAddr() {
				copied = fix.new(t).Elem()
				shadowCopy(v, unsafe.Pointer(copied.Addr().Pointer()))
				_, changed = fix.fixStruct(copied)
				return
			}

			ptr := unsafe.Pointer(v.Addr().Pointer())
			p := unsafe.Pointer(uintptr(ptr) + pf.Offset)
			shadowCopy(fixed, p)
		}
	}

	return
}
