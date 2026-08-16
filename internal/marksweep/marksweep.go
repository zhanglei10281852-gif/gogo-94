// Package marksweep implements the tracing collector every other collector here
// is measured against.
//
// The two phases are kept strictly apart. Marking never frees anything and
// sweeping never follows a reference, which is what makes the collector's one real
// invariant checkable: after a cycle, the set of surviving objects is exactly the
// set the roots can reach. Mark bits belong to the cycle, not to the object, so
// they are allocated fresh for each collection rather than carried over.
package marksweep

import (
	"fmt"
	"sort"

	"Reclaimer/internal/heap"
)

// Phase names a stage of a collection.
type Phase string

// The phases in the order they run.
const (
	PhaseMark  Phase = "mark"
	PhaseSweep Phase = "sweep"
)

// Event is one recorded step of a collection.
type Event struct {
	Phase  Phase  `json:"phase"`
	Object int    `json:"object"`
	Label  string `json:"label"`
	Detail string `json:"detail"`
}

// Result is the outcome of one collection.
type Result struct {
	Marked      []int   `json:"marked"`
	Swept       []int   `json:"swept"`
	Retained    []int   `json:"retained"`
	BytesBefore int     `json:"bytes_before"`
	BytesAfter  int     `json:"bytes_after"`
	BytesFreed  int     `json:"bytes_freed"`
	SlotsBefore int     `json:"live_before"`
	SlotsAfter  int     `json:"live_after"`
	Events      []Event `json:"events"`
	Explanation string  `json:"explanation"`
}

// Options controls one collection.
type Options struct {
	// Trace records one event per marked and swept object. It costs nothing but
	// memory and is what makes a wrong answer explainable.
	Trace bool
}

// Collect runs a full mark and sweep over the heap in place.
func Collect(h *heap.Heap, options Options) (Result, error) {
	if h == nil {
		return Result{}, fmt.Errorf("a collection needs a heap")
	}
	if err := h.Validate(); err != nil {
		return Result{}, fmt.Errorf("refusing to collect an inconsistent heap: %w", err)
	}
	result := Result{
		BytesBefore: h.Bytes(),
		SlotsBefore: h.Live(),
		Marked:      []int{},
		Swept:       []int{},
		Retained:    []int{},
		Events:      []Event{},
	}
	marks := Mark(h)
	for _, id := range sortedKeys(marks) {
		result.Marked = append(result.Marked, id)
		if options.Trace {
			result.Events = append(result.Events, Event{
				Phase: PhaseMark, Object: id, Label: labelOf(h, id),
				Detail: fmt.Sprintf("reached from %s", describeRoots(h, id)),
			})
		}
	}
	swept, events, err := Sweep(h, marks, options)
	if err != nil {
		return Result{}, err
	}
	result.Swept = swept
	result.Events = append(result.Events, events...)
	result.Retained = h.IDs()
	result.BytesAfter = h.Bytes()
	result.SlotsAfter = h.Live()
	result.BytesFreed = result.BytesBefore - result.BytesAfter
	result.finalise()
	if err := h.Validate(); err != nil {
		return result, fmt.Errorf("the heap is inconsistent after sweeping: %w", err)
	}
	return result, nil
}

// Mark returns the set of slots the roots can reach. It reads the heap and changes
// nothing.
func Mark(h *heap.Heap) map[int]bool {
	marks := map[int]bool{}
	worklist := append([]int(nil), h.Roots()...)
	for len(worklist) > 0 {
		id := worklist[len(worklist)-1]
		worklist = worklist[:len(worklist)-1]
		if id == heap.Nil || !h.Occupied(id) || marks[id] {
			continue
		}
		marks[id] = true
		object := h.Object(id)
		for index := len(object.Fields) - 1; index >= 0; index-- {
			field := object.Fields[index]
			if field == heap.Nil || !h.Occupied(field) || marks[field] {
				continue
			}
			worklist = append(worklist, field)
		}
	}
	return marks
}

// Sweep frees every occupied slot that carries no mark. It follows no references,
// so an object whose fields point at freed slots is still freed rather than
// resurrected.
func Sweep(h *heap.Heap, marks map[int]bool, options Options) ([]int, []Event, error) {
	swept := []int{}
	events := []Event{}
	for _, id := range h.IDs() {
		if marks[id] {
			continue
		}
		object := h.Object(id)
		if object.Pinned {
			if options.Trace {
				events = append(events, Event{
					Phase: PhaseSweep, Object: id, Label: object.Label,
					Detail: "unreachable but pinned, so it is kept",
				})
			}
			continue
		}
		label := object.Label
		bytes := object.Bytes
		if err := h.Free(id); err != nil {
			return nil, nil, err
		}
		swept = append(swept, id)
		if options.Trace {
			events = append(events, Event{
				Phase: PhaseSweep, Object: id, Label: label,
				Detail: fmt.Sprintf("unreachable, %d byte(s) reclaimed", bytes),
			})
		}
	}
	return swept, events, nil
}

// finalise writes the explanation for a completed collection.
func (r *Result) finalise() {
	r.Explanation = fmt.Sprintf("marked %d object(s), swept %d object(s), reclaimed %d byte(s); %d object(s) remain",
		len(r.Marked), len(r.Swept), r.BytesFreed, r.SlotsAfter)
}

// Verify checks the invariant a tracing collector exists to uphold: after a cycle
// the surviving objects are exactly the reachable ones, and nothing reachable was
// freed.
func Verify(h *heap.Heap, result Result) error {
	live := h.ReachableSet()
	for _, id := range h.IDs() {
		if !live[id] && !h.Object(id).Pinned {
			return fmt.Errorf("slot %d survived the collection but no root reaches it", id)
		}
	}
	for _, id := range result.Marked {
		if !h.Occupied(id) {
			return fmt.Errorf("slot %d was marked and then freed", id)
		}
	}
	for _, id := range result.Swept {
		if h.Occupied(id) {
			return fmt.Errorf("slot %d was swept and is still occupied", id)
		}
	}
	return nil
}

// sortedKeys returns the marked slots in increasing order.
func sortedKeys(marks map[int]bool) []int {
	out := make([]int, 0, len(marks))
	for id, marked := range marks {
		if marked {
			out = append(out, id)
		}
	}
	sort.Ints(out)
	return out
}

// labelOf returns the label of a slot, or a placeholder when it is free.
func labelOf(h *heap.Heap, id int) string {
	if object := h.Object(id); object != nil {
		return object.Label
	}
	return "<free>"
}

// describeRoots renders how an object was reached.
func describeRoots(h *heap.Heap, id int) string {
	if names := h.RootsPointingAt(id); len(names) > 0 {
		return fmt.Sprintf("root(s) %v", names)
	}
	path := h.Paths(id)
	if len(path) == 0 {
		return "nothing"
	}
	return fmt.Sprintf("a path of length %d", len(path)-1)
}
