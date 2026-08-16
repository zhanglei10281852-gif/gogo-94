// Package copying implements a two-space copying collector.
//
// The collector evacuates the reachable objects from one space into another with
// Cheney's algorithm: a scan pointer chases an allocation pointer through to-space,
// so no explicit worklist is needed and the survivors come out in breadth first
// order, compacted into consecutive slots. The forwarding table is the whole trick.
// An object that has already been evacuated must be recognised on the second visit
// and its existing copy reused, otherwise a shared object becomes two objects and
// the program silently loses the identity it relied on.
package copying

import (
	"fmt"
	"sort"

	"Reclaimer/internal/heap"
)

// Result is the outcome of one evacuation.
type Result struct {
	ToSpace     *heap.Heap  `json:"-"`
	Forwarded   map[int]int `json:"forwarded"`
	Order       []int       `json:"evacuation_order"`
	Abandoned   []int       `json:"abandoned"`
	BytesBefore int         `json:"bytes_before"`
	BytesAfter  int         `json:"bytes_after"`
	BytesFreed  int         `json:"bytes_freed"`
	SlotsBefore int         `json:"live_before"`
	SlotsAfter  int         `json:"live_after"`
	Compacted   bool        `json:"compacted"`
	Explanation string      `json:"explanation"`
}

// Collect evacuates the reachable objects of the heap into a fresh space of the
// same capacity and returns it. The source heap is left untouched, which is what
// lets a caller compare the two spaces afterwards.
func Collect(from *heap.Heap) (Result, error) {
	if from == nil {
		return Result{}, fmt.Errorf("an evacuation needs a heap")
	}
	if err := from.Validate(); err != nil {
		return Result{}, fmt.Errorf("refusing to evacuate an inconsistent heap: %w", err)
	}
	to, err := heap.New(from.Capacity())
	if err != nil {
		return Result{}, err
	}
	result := Result{
		ToSpace:     to,
		Forwarded:   map[int]int{},
		Order:       []int{},
		Abandoned:   []int{},
		BytesBefore: from.Bytes(),
		SlotsBefore: from.Live(),
	}
	// The queue of evacuated objects whose fields still refer to from-space. This is
	// Cheney's scan pointer, expressed as a slice index rather than an address.
	scan := 0
	evacuate := func(id int) (int, error) {
		if id == heap.Nil || !from.Occupied(id) {
			return heap.Nil, nil
		}
		if target, done := result.Forwarded[id]; done {
			return target, nil
		}
		source := from.Object(id)
		// The copy carries no fields yet: they are filled in during the scan, once
		// their own targets have been forwarded.
		blanks := make([]int, len(source.Fields))
		for index := range blanks {
			blanks[index] = heap.Nil
		}
		target, err := to.Allocate(source.Label, source.Kind, source.Bytes, blanks)
		if err != nil {
			return heap.Nil, err
		}
		copied := to.Object(target)
		copied.Generation = source.Generation
		copied.Age = source.Age
		copied.Pinned = source.Pinned
		result.Forwarded[id] = target
		result.Order = append(result.Order, id)
		return target, nil
	}
	for _, name := range from.RootNames() {
		id, _ := from.Root(name)
		target, err := evacuate(id)
		if err != nil {
			return Result{}, err
		}
		if target == heap.Nil {
			continue
		}
		if err := to.AddRoot(name, target); err != nil {
			return Result{}, err
		}
	}
	for scan < len(result.Order) {
		sourceID := result.Order[scan]
		scan++
		source := from.Object(sourceID)
		targetID := result.Forwarded[sourceID]
		for index, field := range source.Fields {
			forwarded, err := evacuate(field)
			if err != nil {
				return Result{}, err
			}
			if err := to.Store(targetID, index, forwarded); err != nil {
				return Result{}, err
			}
		}
	}
	for _, id := range from.IDs() {
		if _, kept := result.Forwarded[id]; !kept {
			result.Abandoned = append(result.Abandoned, id)
		}
	}
	sort.Ints(result.Abandoned)
	result.BytesAfter = to.Bytes()
	result.SlotsAfter = to.Live()
	result.BytesFreed = result.BytesBefore - result.BytesAfter
	result.Compacted = compacted(to)
	result.finalise()
	if err := to.Validate(); err != nil {
		return result, fmt.Errorf("to-space is inconsistent after evacuation: %w", err)
	}
	return result, nil
}

// compacted reports whether the survivors occupy the lowest slots with no gaps,
// which is the property a copying collector buys over a sweeping one.
func compacted(h *heap.Heap) bool {
	ids := h.IDs()
	for index, id := range ids {
		if id != index {
			return false
		}
	}
	return true
}

// finalise writes the explanation for a completed evacuation.
func (r *Result) finalise() {
	r.Explanation = fmt.Sprintf("evacuated %d object(s) into %d consecutive slot(s), abandoned %d object(s) and %d byte(s)",
		len(r.Order), r.SlotsAfter, len(r.Abandoned), r.BytesFreed)
}

// Verify checks the invariants an evacuation must uphold: every reachable object
// of the source appears exactly once in the target, the reference structure is
// preserved under forwarding, and the survivors are compacted.
func Verify(from *heap.Heap, result Result) error {
	reachable := from.Reachable()
	if len(reachable) != result.SlotsAfter {
		return fmt.Errorf("%d object(s) were reachable but %d were evacuated", len(reachable), result.SlotsAfter)
	}
	seen := map[int]bool{}
	for source, target := range result.Forwarded {
		if !from.Occupied(source) {
			return fmt.Errorf("slot %d was forwarded but holds nothing in from-space", source)
		}
		if seen[target] {
			return fmt.Errorf("two source objects were forwarded to slot %d", target)
		}
		seen[target] = true
	}
	for _, id := range reachable {
		target, ok := result.Forwarded[id]
		if !ok {
			return fmt.Errorf("reachable slot %d was not evacuated", id)
		}
		source := from.Object(id)
		copied := result.ToSpace.Object(target)
		if copied == nil {
			return fmt.Errorf("slot %d forwarded to %d, which holds nothing", id, target)
		}
		if copied.Label != source.Label || copied.Bytes != source.Bytes {
			return fmt.Errorf("the copy of slot %d does not match the original", id)
		}
		if len(copied.Fields) != len(source.Fields) {
			return fmt.Errorf("the copy of slot %d has %d field(s), the original has %d",
				id, len(copied.Fields), len(source.Fields))
		}
		for index, field := range source.Fields {
			want := heap.Nil
			if field != heap.Nil && from.Occupied(field) {
				want = result.Forwarded[field]
			}
			if copied.Fields[index] != want {
				return fmt.Errorf("field %d of slot %d points at %d in to-space, want %d",
					index, id, copied.Fields[index], want)
			}
		}
	}
	for _, name := range from.RootNames() {
		id, _ := from.Root(name)
		target, ok := result.ToSpace.Root(name)
		if !ok {
			return fmt.Errorf("root %q was not carried over", name)
		}
		if target != result.Forwarded[id] {
			return fmt.Errorf("root %q points at %d in to-space, want %d", name, target, result.Forwarded[id])
		}
	}
	if !result.Compacted {
		return fmt.Errorf("the survivors are not compacted into the lowest slots")
	}
	return nil
}

// SharedObjects returns the slots more than one object refers to, which are the
// ones a broken forwarding table splits into duplicates.
func SharedObjects(h *heap.Heap) []int {
	out := []int{}
	for _, id := range h.IDs() {
		if h.InternalReferences(id)+h.RootReferences(id) > 1 {
			out = append(out, id)
		}
	}
	return out
}
