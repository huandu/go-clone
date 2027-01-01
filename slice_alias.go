// Copyright 2026 Huan Du. All rights reserved.
// Licensed under the MIT license that can be found in the LICENSE file.

package clone

import (
	"reflect"
	"sort"
	"sync"
	"unsafe"
)

// sliceHeader mirrors the runtime layout of a slice.
// Data is a pointer, not an uintptr, so assigning a sliceHeader is a typed
// store that runs the GC write barrier.
type sliceHeader struct {
	Data unsafe.Pointer
	Len  int
	Cap  int
}

const ptrSize = unsafe.Sizeof(uintptr(0))

// pointerOffsets returns the sorted byte offsets of all GC pointer words within
// a single value of type t. It is used to decide whether two element types can
// safely share a backing array: the representative type chosen for a merged
// segment must cover every pointer offset that any view in the segment writes,
// so the GC never misses a pointer while it may conservatively scan extra words.
var pointerOffsetsCache sync.Map // reflect.Type -> []uintptr

func pointerOffsets(t reflect.Type) []uintptr {
	if v, ok := pointerOffsetsCache.Load(t); ok {
		return v.([]uintptr)
	}
	var offs []uintptr
	collectPointerOffsets(t, 0, &offs)
	sort.Slice(offs, func(i, j int) bool { return offs[i] < offs[j] })
	// Deduplicate.
	out := offs[:0]
	for i, off := range offs {
		if i == 0 || off != offs[i-1] {
			out = append(out, off)
		}
	}
	pointerOffsetsCache.Store(t, out)
	return out
}

func collectPointerOffsets(t reflect.Type, base uintptr, out *[]uintptr) {
	switch t.Kind() {
	case reflect.Ptr, reflect.Map, reflect.Chan, reflect.Func,
		reflect.UnsafePointer, reflect.Slice, reflect.String:
		*out = append(*out, base)
	case reflect.Interface:
		*out = append(*out, base, base+ptrSize)
	case reflect.Array:
		et := t.Elem()
		sz := et.Size()
		for i := 0; i < t.Len(); i++ {
			collectPointerOffsets(et, base+uintptr(i)*sz, out)
		}
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			collectPointerOffsets(f.Type, base+f.Offset, out)
		}
	}
}

func pointerOffsetsSubset(sub, sup []uintptr) bool {
	i, j := 0, 0
	for i < len(sub) {
		for j < len(sup) && sup[j] < sub[i] {
			j++
		}
		if j == len(sup) || sup[j] != sub[i] {
			return false
		}
		i++
		j++
	}
	return true
}

type sliceView struct {
	data     uintptr
	length   int
	cap      int
	t        reflect.Type // slice type
	elem     reflect.Type // element type
	elemSize uintptr
	ptrs     []uintptr // pointer offsets of elem
}

type scanState struct {
	allocator  *Allocator
	visited    map[visit]struct{}
	fieldAddrs []visit // Addresses of all addressable struct fields.
	ptrVisits  []visit // Visit keys of all non-nil pointers in the graph.
	views      []sliceView
}

func (s *scanState) mark(vst visit) bool {
	if _, ok := s.visited[vst]; ok {
		return false
	}
	s.visited[vst] = struct{}{}
	return true
}

// scan mirrors cloneState.clone's graph traversal, collecting every slice view
// that the second pass will encounter without allocating any cloned memory.
func (s *scanState) scan(v reflect.Value) {
	if !v.IsValid() || s.allocator.isScalar(v.Kind()) {
		return
	}

	switch v.Kind() {
	case reflect.Array:
		if s.allocator.isScalar(v.Type().Elem().Kind()) {
			return
		}
		for i := 0; i < v.Len(); i++ {
			s.scan(v.Index(i))
		}
	case reflect.Chan:
		return
	case reflect.Interface:
		if !v.IsNil() {
			s.scan(v.Elem())
		}
	case reflect.Map:
		if v.IsNil() || !s.mark(makeMapVisit(v)) {
			return
		}
		t := v.Type()
		if s.allocator.isScalar(t.Key().Kind()) && s.allocator.isScalar(t.Elem().Kind()) {
			return
		}
		for iter := mapIter(v); iter.Next(); {
			s.scan(iter.Key())
			s.scan(iter.Value())
		}
	case reflect.Ptr:
		if v.IsNil() || s.allocator.isOpaquePointer(v.Type()) {
			return
		}
		vst := makePtrVisit(v)
		s.ptrVisits = append(s.ptrVisits, vst)
		if !s.mark(vst) {
			return
		}
		src := v.Elem()
		switch src.Kind() {
		case reflect.Struct:
			s.scanStruct(src)
		case reflect.Array:
			if s.allocator.isScalar(src.Type().Elem().Kind()) {
				return
			}
			for i := 0; i < src.Len(); i++ {
				s.scan(src.Index(i))
			}
		default:
			s.scan(src)
		}
	case reflect.Slice:
		if v.IsNil() {
			return
		}
		t := v.Type()
		num, c := v.Len(), v.Cap()
		if !s.mark(makeSliceVisit(v.Pointer(), num, c, t)) {
			return
		}
		elem := t.Elem()
		s.views = append(s.views, sliceView{
			data:     v.Pointer(),
			length:   num,
			cap:      c,
			t:        t,
			elem:     elem,
			elemSize: elem.Size(),
			ptrs:     pointerOffsets(elem),
		})
		if !s.allocator.isScalar(elem.Kind()) {
			for i := 0; i < num; i++ {
				s.scan(v.Index(i))
			}
		}
	case reflect.Struct:
		s.scanStruct(v)
	case reflect.String:
		return
	}
}

func (s *scanState) scanStruct(v reflect.Value) {
	t := v.Type()
	st := s.allocator.loadStructType(t)

	// Mirror copyStruct's field-address registration for all addressable
	// fields so cycle detection behaves identically to the clone pass.
	for i := 0; i < t.NumField(); i++ {
		field := v.Field(i)
		if field.CanAddr() {
			vst := visit{p: field.Addr().Pointer(), t: reflect.PtrTo(field.Type())}
			s.fieldAddrs = append(s.fieldAddrs, vst)
			s.mark(vst)
		}
	}

	// Only fields cloned by copyStruct need their contents scanned.
	for _, pf := range st.PointerFields {
		s.scan(v.Field(int(pf.Index)))
	}
}

type sliceSegment struct {
	start, end uintptr
	elemSize   uintptr
	rep        reflect.Type // representative element type (most pointer info)
	repPtrs    []uintptr
	views      []*sliceView
}

// planSliceHeaders groups scanned slice views into non-overlapping byte segments
// of compatible element types, allocates one backing array per segment, and
// returns the pre-allocated slice header for every view.
func planSliceHeaders(views []sliceView, allocator *Allocator) map[visit]reflect.Value {
	if len(views) == 0 {
		return nil
	}

	sort.Slice(views, func(i, j int) bool {
		if views[i].data != views[j].data {
			return views[i].data < views[j].data
		}
		if views[i].cap != views[j].cap {
			return views[i].cap < views[j].cap
		}
		return views[i].t.String() < views[j].t.String()
	})

	// Sorted views belonging to one segment are contiguous, so a segment can
	// record an index range [lo, hi) into views instead of a []*sliceView.
	type segInfo struct {
		start, end uintptr
		elemSize   uintptr
		rep        reflect.Type
		repPtrs    []uintptr
		lo, hi     int
	}
	var segs []segInfo
	for i := range views {
		v := &views[i]
		if v.data == 0 || v.cap == 0 || v.elemSize == 0 {
			continue
		}
		end := v.data + uintptr(v.cap)*v.elemSize

		if len(segs) > 0 {
			seg := &segs[len(segs)-1]
			if v.data < seg.end && v.elemSize == seg.elemSize &&
				(v.data-seg.start)%seg.elemSize == 0 &&
				(pointerOffsetsSubset(v.ptrs, seg.repPtrs) || pointerOffsetsSubset(seg.repPtrs, v.ptrs)) {
				seg.hi = i + 1
				if end > seg.end {
					seg.end = end
				}
				if pointerOffsetsSubset(seg.repPtrs, v.ptrs) && len(v.ptrs) > len(seg.repPtrs) {
					seg.rep, seg.repPtrs = v.elem, v.ptrs
				}
				continue
			}
		}

		segs = append(segs, segInfo{
			start:    v.data,
			end:      end,
			elemSize: v.elemSize,
			rep:      v.elem,
			repPtrs:  v.ptrs,
			lo:       i,
			hi:       i + 1,
		})
	}

	// If no segment merged more than one view, every view gets its own backing
	// array — exactly what the clone pass would allocate on its own. Returning
	// nil skips the header array, the pending map, and all pending lookups.
	merged := false
	for _, seg := range segs {
		if seg.hi > seg.lo+1 {
			merged = true
			break
		}
	}
	if !merged {
		return nil
	}

	pending := make(map[visit]reflect.Value, len(views))
	// All slice headers live in one backing array so they escape once total.
	hdrs := make([]sliceHeader, len(views))
	hi := 0
	for _, seg := range segs {
		span := seg.end - seg.start
		numElems := span / seg.elemSize
		if span%seg.elemSize != 0 {
			numElems++
		}
		nv := allocator.MakeSlice(reflect.SliceOf(seg.rep), int(numElems), int(numElems))
		for i := seg.lo; i < seg.hi; i++ {
			v := &views[i]
			off := v.data - seg.start
			// Derive the element address through reflect rather than uintptr
			// arithmetic so checkptr can verify the pointer stays in-bounds.
			elemPtr := nv.Index(int(off / seg.elemSize)).Addr().UnsafePointer()
			hdrs[hi] = sliceHeader{
				Data: elemPtr,
				Len:  v.length,
				Cap:  v.cap,
			}
			final := reflect.NewAt(v.t, unsafe.Pointer(&hdrs[hi])).Elem()
			pending[makeSliceVisit(v.data, v.length, v.cap, v.t)] = final
			hi++
		}
	}

	return pending
}

// Register referenced elements before copying the slice so cycles between
// elements resolve to the cloned backing array. Search the scanned pointers
// instead of walking every element of a potentially large scalar slice.
func (state *cloneState) registerSliceElements(start uintptr, dst reflect.Value) {
	ptrs := state.ptrVisits
	if len(ptrs) == 0 || dst.Len() == 0 {
		return
	}
	elem := dst.Type().Elem()
	size := elem.Size()
	if size == 0 {
		return
	}

	end := start + uintptr(dst.Len())*size
	i := sort.Search(len(ptrs), func(i int) bool { return ptrs[i].p >= start })
	for ; i < len(ptrs) && ptrs[i].p < end; i++ {
		ptr := ptrs[i]
		offset := ptr.p - start
		if ptr.t.Elem() == elem && offset%size == 0 {
			state.registerAddress(ptr, dst.Index(int(offset/size)).Addr())
		}
	}
}

// cloneSlowly performs a read-only first pass to collect all slice views,
// merges overlapping views of compatible types into shared backing arrays, and
// then runs the clone pass with every slice destination pre-allocated. Because
// all slice backing arrays exist before the clone pass starts, cyclic pointers
// through slices are handled by the ordinary visited/invalidPointers mechanism.
func (allocator *Allocator) cloneSlowly(v reflect.Value, inCustomFunc bool) reflect.Value {
	if !v.IsValid() {
		return v
	}

	scan := &scanState{
		allocator: allocator,
		visited:   make(map[visit]struct{}, 64),
	}
	scan.scan(v)

	// Only fields whose addresses are actually referenced by pointers need
	// registration in the clone pass. Use lazily grown slices during the scan
	// so graphs without field pointers avoid extra map allocations.
	var referencedFields map[visit]struct{}
	if len(scan.ptrVisits) > 0 && len(scan.fieldAddrs) > 0 {
		ptrs := make(map[visit]struct{}, len(scan.ptrVisits))
		for _, vst := range scan.ptrVisits {
			ptrs[vst] = struct{}{}
		}
		for _, vst := range scan.fieldAddrs {
			if _, ok := ptrs[vst]; ok {
				if referencedFields == nil {
					referencedFields = make(map[visit]struct{})
				}
				referencedFields[vst] = struct{}{}
			}
		}
	}

	state := &cloneState{
		allocator:        allocator,
		visited:          make(visitMap, len(scan.visited)),
		invalid:          invalidPointers{},
		referencedFields: referencedFields,
		pendingSlices:    planSliceHeaders(scan.views, allocator),
	}

	if len(scan.views) != 0 {
		ptrs := scan.ptrVisits
		if len(ptrs) > 1 {
			sort.Slice(ptrs, func(i, j int) bool { return ptrs[i].p < ptrs[j].p })
		}
		state.ptrVisits = ptrs
	}

	if inCustomFunc {
		state.skipCustomFuncValue = v
	}

	cloned := state.clone(v)
	state.fix(cloned)
	return cloned
}
