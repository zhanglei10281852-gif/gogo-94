// Package refcount implements reference counting with a cycle collector.
//
// Counting is exact and immediate: an object dies the moment its count reaches
// zero, and the decrements that death causes are applied transitively. What
// counting cannot do is reclaim a cycle, because every member of a cycle keeps
// every other member's count above zero. The cycle collector closes that gap by
// trial deletion: it subtracts the references that are internal to a candidate
// subgraph and calls whatever still has no external reference garbage.
package refcount

import (
	"fmt"
	"sort"

	"Reclaimer/internal/heap"
)

// Counts is the reference count of every occupied slot.
type Counts map[int]int

// Compute derives the counts from the heap: one for every named root bound to a
// slot, plus one for every field of an occupied object pointing at it.
func Compute(h *heap.Heap) Counts {
	counts := Counts{}
	for _, id := range h.IDs() {
		counts[id] = h.RootReferences(id) + h.InternalReferences(id)
	}
	return counts
}

// Sorted returns the slots with a count, in increasing slot order.
func (c Counts) Sorted() []int {
	out := make([]int, 0, len(c))
	for id := range c {
		out = append(out, id)
	}
	sort.Ints(out)
	return out
}

// Zero returns the slots whose count has reached zero.
func (c Counts) Zero() []int {
	out := []int{}
	for _, id := range c.Sorted() {
		if c[id] == 0 {
			out = append(out, id)
		}
	}
	return out
}

// Result is the outcome of one reclamation pass.
type Result struct {
	Counts      map[int]int `json:"counts"`
	Freed       []int       `json:"freed"`
	Cyclic      []int       `json:"cyclic"`
	Cycles      [][]int     `json:"cycles"`
	Leaked      []int       `json:"leaked"`
	BytesBefore int         `json:"bytes_before"`
	BytesAfter  int         `json:"bytes_after"`
	BytesFreed  int         `json:"bytes_freed"`
	Explanation string      `json:"explanation"`
}

// Options controls one reclamation pass.
type Options struct {
	// CollectCycles enables trial deletion. With it off, the pass reclaims exactly
	// what plain counting can reclaim, which is what makes the leak visible.
	CollectCycles bool
}

// Collect frees everything plain counting can reclaim, then optionally runs the
// cycle collector over what is left.
func Collect(h *heap.Heap, options Options) (Result, error) {
	if h == nil {
		return Result{}, fmt.Errorf("a reclamation needs a heap")
	}
	if err := h.Validate(); err != nil {
		return Result{}, fmt.Errorf("refusing to collect an inconsistent heap: %w", err)
	}
	result := Result{
		BytesBefore: h.Bytes(),
		Freed:       []int{},
		Cyclic:      []int{},
		Cycles:      [][]int{},
		Leaked:      []int{},
	}
	freed, err := reclaimZero(h)
	if err != nil {
		return Result{}, err
	}
	result.Freed = freed
	if options.CollectCycles {
		cyclic, err := CollectCycles(h)
		if err != nil {
			return Result{}, err
		}
		result.Cyclic = cyclic
		result.Freed = append(result.Freed, cyclic...)
		sort.Ints(result.Freed)
	}
	result.Cycles = h.Cycles()
	result.Counts = Compute(h)
	result.Leaked = leaked(h)
	result.BytesAfter = h.Bytes()
	result.BytesFreed = result.BytesBefore - result.BytesAfter
	result.finalise()
	if err := h.Validate(); err != nil {
		return result, fmt.Errorf("the heap is inconsistent after reclamation: %w", err)
	}
	return result, nil
}

// reclaimZero frees every slot whose count is zero and applies the decrements that
// each death causes, repeating until nothing is left at zero.
func reclaimZero(h *heap.Heap) ([]int, error) {
	freed := []int{}
	for {
		counts := Compute(h)
		batch := []int{}
		for _, id := range counts.Zero() {
			if h.Object(id).Pinned {
				continue
			}
			batch = append(batch, id)
		}
		if len(batch) == 0 {
			return freed, nil
		}
		for _, id := range batch {
			if err := h.Free(id); err != nil {
				return nil, err
			}
			freed = append(freed, id)
		}
		// Freeing an object drops the references its fields held, which is what the
		// next iteration observes. Dangling fields in still-live objects are cleared
		// so the heap stays consistent.
		if err := clearDangling(h); err != nil {
			return nil, err
		}
	}
}

// clearDangling replaces references to freed slots with nil.
func clearDangling(h *heap.Heap) error {
	for _, id := range h.IDs() {
		object := h.Object(id)
		for index, field := range object.Fields {
			if field == heap.Nil || h.Occupied(field) {
				continue
			}
			if err := h.Store(id, index, heap.Nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// CollectCycles reclaims the groups of objects that keep each other alive while
// nothing outside the group refers to them. The candidates are the slots no root
// can reach; within that set, a slot is garbage when every reference it carries
// comes from another candidate.
func CollectCycles(h *heap.Heap) ([]int, error) {
	candidates := map[int]bool{}
	for _, id := range h.Unreachable() {
		candidates[id] = true
	}
	if len(candidates) == 0 {
		return []int{}, nil
	}
	// Trial deletion: subtract the internal references and see what is left.
	external := map[int]int{}
	for id := range candidates {
		external[id] = h.RootReferences(id)
	}
	for _, holder := range h.IDs() {
		for _, field := range h.Object(holder).Fields {
			if field == heap.Nil || !candidates[field] {
				continue
			}
			if candidates[holder] {
				continue
			}
			external[field]++
		}
	}
	garbage := []int{}
	for id := range candidates {
		if external[id] == 0 && !h.Object(id).Pinned {
			garbage = append(garbage, id)
		}
	}
	sort.Ints(garbage)
	for _, id := range garbage {
		if err := h.Free(id); err != nil {
			return nil, err
		}
	}
	if err := clearDangling(h); err != nil {
		return nil, err
	}
	return garbage, nil
}

// leaked returns the occupied slots no root can reach, which after a complete
// reclamation must be empty.
func leaked(h *heap.Heap) []int {
	out := []int{}
	for _, id := range h.Unreachable() {
		if h.Object(id).Pinned {
			continue
		}
		out = append(out, id)
	}
	return out
}

// finalise writes the explanation for a completed pass.
func (r *Result) finalise() {
	r.Explanation = fmt.Sprintf("freed %d object(s) and %d byte(s); %d of them were cyclic; %d unreachable object(s) remain",
		len(r.Freed), r.BytesFreed, len(r.Cyclic), len(r.Leaked))
}

// Drop removes a named root and reclaims whatever that release makes garbage.
func Drop(h *heap.Heap, root string, options Options) (Result, error) {
	if err := h.DropRoot(root); err != nil {
		return Result{}, err
	}
	return Collect(h, options)
}

// Verify checks that counting agrees with reachability: a slot with a positive
// count that no root reaches is either part of a cycle or a leak, and a slot with a
// zero count must not be occupied.
func Verify(h *heap.Heap) error {
	counts := Compute(h)
	for _, id := range h.IDs() {
		if counts[id] == 0 && !h.Object(id).Pinned {
			return fmt.Errorf("slot %d is occupied with a reference count of zero", id)
		}
	}
	live := h.ReachableSet()
	cyclic := map[int]bool{}
	for _, cycle := range h.Cycles() {
		for _, id := range cycle {
			cyclic[id] = true
		}
	}
	for _, id := range h.Unreachable() {
		if h.Object(id).Pinned {
			continue
		}
		if !cyclic[id] && !live[id] {
			// An unreachable object outside every cycle must have been reclaimed by
			// plain counting, so finding one means a decrement was missed.
			return fmt.Errorf("slot %d is unreachable, acyclic and still occupied", id)
		}
	}
	return nil
}
