// Package finalize models finalizers and the resurrection they can cause.
//
// A finalizer turns "unreachable" into "unreachable, but not yet collectable".
// The object has to survive the cycle that discovered it so its finalizer can run,
// and the finalizer may store the object somewhere reachable again, which is
// resurrection. An object is finalized at most once, so a resurrected object that
// becomes unreachable a second time is collected without ceremony.
package finalize

import (
	"fmt"
	"sort"

	"Reclaimer/internal/heap"
)

// State is where a registered object stands in its finalization life cycle.
type State string

// The finalization states.
const (
	StateRegistered State = "registered"
	StateQueued     State = "queued"
	StateFinalized  State = "finalized"
)

// Registration is one registered finalizer.
type Registration struct {
	Object    int    `json:"object"`
	Name      string `json:"name"`
	State     State  `json:"state"`
	Resurrect string `json:"resurrect_as,omitempty"`
}

// Queue holds the registrations and the pending finalization work.
type Queue struct {
	registrations map[int]*Registration
	pending       []int
	runs          int
	resurrections int
}

// NewQueue returns an empty queue.
func NewQueue() *Queue {
	return &Queue{registrations: map[int]*Registration{}, pending: []int{}}
}

// Register attaches a named finalizer to an object. Registering twice for the same
// object replaces the finalizer, which matches the "at most one" rule.
func (q *Queue) Register(h *heap.Heap, id int, name, resurrectAs string) error {
	if !h.Occupied(id) {
		return fmt.Errorf("slot %d holds nothing to register a finalizer for", id)
	}
	if name == "" {
		return fmt.Errorf("a finalizer needs a name")
	}
	if existing, ok := q.registrations[id]; ok && existing.State == StateFinalized {
		return fmt.Errorf("slot %d has already been finalized and cannot be registered again", id)
	}
	q.registrations[id] = &Registration{
		Object: id, Name: name, State: StateRegistered, Resurrect: resurrectAs,
	}
	return nil
}

// Registered returns the registrations in slot order.
func (q *Queue) Registered() []Registration {
	out := make([]Registration, 0, len(q.registrations))
	for _, registration := range q.registrations {
		out = append(out, *registration)
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Object < out[b].Object })
	return out
}

// Pending returns the queued slots in the order they were discovered.
func (q *Queue) Pending() []int { return append([]int(nil), q.pending...) }

// Runs is the number of finalizers that have run.
func (q *Queue) Runs() int { return q.runs }

// Resurrections is the number of finalizers that made their object reachable again.
func (q *Queue) Resurrections() int { return q.resurrections }

// Registration returns the registration of a slot.
func (q *Queue) Registration(id int) (Registration, bool) {
	registration, ok := q.registrations[id]
	if !ok {
		return Registration{}, false
	}
	return *registration, true
}

// Discovery is what a collection cycle reports about finalizable objects.
type Discovery struct {
	Queued      []int  `json:"queued"`
	Collectable []int  `json:"collectable"`
	Explanation string `json:"explanation"`
}

// Discover partitions the unreachable objects into those that must be kept for
// finalization and those that may be collected now. A registered object is queued
// and reported as not collectable; everything else, including an already finalized
// object, is collectable.
func (q *Queue) Discover(h *heap.Heap) Discovery {
	discovery := Discovery{Queued: []int{}, Collectable: []int{}}
	for _, id := range h.Unreachable() {
		registration, ok := q.registrations[id]
		if !ok || registration.State == StateFinalized {
			discovery.Collectable = append(discovery.Collectable, id)
			continue
		}
		if registration.State == StateRegistered {
			registration.State = StateQueued
			q.pending = append(q.pending, id)
		}
		discovery.Queued = append(discovery.Queued, id)
	}
	discovery.Explanation = fmt.Sprintf("%d object(s) queued for finalization, %d collectable now",
		len(discovery.Queued), len(discovery.Collectable))
	return discovery
}

// Retained returns the slots a collection must not free because they are waiting to
// be finalized.
func (q *Queue) Retained() map[int]bool {
	out := map[int]bool{}
	for id, registration := range q.registrations {
		if registration.State == StateQueued {
			out[id] = true
		}
	}
	return out
}

// RunResult is the outcome of running the queue.
type RunResult struct {
	Ran            []int    `json:"ran"`
	Resurrected    []int    `json:"resurrected"`
	Names          []string `json:"names"`
	NowCollectable []int    `json:"now_collectable"`
	Explanation    string   `json:"explanation"`
}

// Run runs every pending finalizer in discovery order. A finalizer that carries a
// resurrection name binds that root to its object, which makes the object reachable
// again; every finalizer is marked finalized whether it resurrected or not.
func (q *Queue) Run(h *heap.Heap) (RunResult, error) {
	result := RunResult{Ran: []int{}, Resurrected: []int{}, Names: []string{}, NowCollectable: []int{}}
	pending := q.pending
	q.pending = []int{}
	for _, id := range pending {
		registration, ok := q.registrations[id]
		if !ok {
			continue
		}
		if !h.Occupied(id) {
			return RunResult{}, fmt.Errorf("slot %d was queued for finalization but has been freed", id)
		}
		registration.State = StateFinalized
		q.runs++
		result.Ran = append(result.Ran, id)
		result.Names = append(result.Names, registration.Name)
		if registration.Resurrect == "" {
			result.NowCollectable = append(result.NowCollectable, id)
			continue
		}
		if err := h.AddRoot(registration.Resurrect, id); err != nil {
			return RunResult{}, err
		}
		q.resurrections++
		result.Resurrected = append(result.Resurrected, id)
	}
	result.Explanation = fmt.Sprintf("ran %d finalizer(s), %d object(s) resurrected, %d now collectable",
		len(result.Ran), len(result.Resurrected), len(result.NowCollectable))
	return result, nil
}

// Forget drops a registration, which is how a program cancels a finalizer.
func (q *Queue) Forget(id int) error {
	registration, ok := q.registrations[id]
	if !ok {
		return fmt.Errorf("slot %d has no finalizer to forget", id)
	}
	if registration.State == StateQueued {
		kept := make([]int, 0, len(q.pending))
		for _, pending := range q.pending {
			if pending != id {
				kept = append(kept, pending)
			}
		}
		q.pending = kept
	}
	delete(q.registrations, id)
	return nil
}

// Verify checks the life cycle invariants: nothing is queued twice, nothing
// finalized is queued, and every queued slot is still occupied.
func (q *Queue) Verify(h *heap.Heap) error {
	seen := map[int]bool{}
	for _, id := range q.pending {
		if seen[id] {
			return fmt.Errorf("slot %d is queued for finalization twice", id)
		}
		seen[id] = true
		registration, ok := q.registrations[id]
		if !ok {
			return fmt.Errorf("slot %d is queued but has no registration", id)
		}
		if registration.State != StateQueued {
			return fmt.Errorf("slot %d is queued but its state is %q", id, registration.State)
		}
		if !h.Occupied(id) {
			return fmt.Errorf("slot %d is queued for finalization but holds nothing", id)
		}
	}
	for _, registration := range q.Registered() {
		id := registration.Object
		if q.registrations[id].Object != id {
			return fmt.Errorf("the registration in slot %d claims slot %d", id, q.registrations[id].Object)
		}
		// A registration waiting to be finalized must still have its object: the
		// whole point of queueing is that the collector kept it.
		if registration.State == StateQueued && !h.Occupied(id) {
			return fmt.Errorf("slot %d is waiting to be finalized but holds nothing", id)
		}
	}
	return nil
}
