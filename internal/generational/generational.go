// Package generational implements a two-generation collector with a write barrier.
//
// A minor collection traces only the young generation, which is what makes it
// cheap and also what makes it dangerous: a young object referenced only from an
// old object is reachable, but the trace never visits the old object to find out.
// The write barrier exists solely to close that hole. Every store of a young
// reference into an old object records the old object in the remembered set, and a
// minor collection treats that set as an extra source of roots. An unrecorded
// old-to-young store is not a slow collection, it is a freed live object.
package generational

import (
	"fmt"
	"sort"

	"Reclaimer/internal/heap"
	"Reclaimer/internal/marksweep"
)

// DefaultPromotionAge is the number of minor collections an object must survive
// before it is promoted.
const DefaultPromotionAge = 2

// Collector holds the generational state that does not belong to the heap itself.
type Collector struct {
	heap          *heap.Heap
	remembered    map[int]bool
	promotionAge  int
	minorRuns     int
	majorRuns     int
	barrierHits   int
	barrierChecks int
}

// New wraps a heap in a generational collector.
func New(h *heap.Heap, promotionAge int) (*Collector, error) {
	if h == nil {
		return nil, fmt.Errorf("a collector needs a heap")
	}
	if promotionAge < 1 {
		return nil, fmt.Errorf("the promotion age must be at least 1, got %d", promotionAge)
	}
	return &Collector{heap: h, remembered: map[int]bool{}, promotionAge: promotionAge}, nil
}

// Heap returns the heap under collection.
func (c *Collector) Heap() *heap.Heap { return c.heap }

// PromotionAge is the survival count at which an object moves to the old
// generation.
func (c *Collector) PromotionAge() int { return c.promotionAge }

// Remembered returns the recorded old objects in increasing slot order.
func (c *Collector) Remembered() []int {
	out := make([]int, 0, len(c.remembered))
	for id, recorded := range c.remembered {
		if recorded && c.heap.Occupied(id) {
			out = append(out, id)
		}
	}
	sort.Ints(out)
	return out
}

// BarrierHits is the number of stores the write barrier recorded.
func (c *Collector) BarrierHits() int { return c.barrierHits }

// BarrierChecks is the number of stores the write barrier examined.
func (c *Collector) BarrierChecks() int { return c.barrierChecks }

// MinorRuns and MajorRuns report how many collections have run.
func (c *Collector) MinorRuns() int { return c.minorRuns }

// MajorRuns reports how many full collections have run.
func (c *Collector) MajorRuns() int { return c.majorRuns }

// IsOld reports whether a slot holds an object in the old generation.
func (c *Collector) IsOld(id int) bool {
	object := c.heap.Object(id)
	return object != nil && object.Generation == heap.Old
}

// IsYoung reports whether a slot holds an object in the young generation.
func (c *Collector) IsYoung(id int) bool {
	object := c.heap.Object(id)
	return object != nil && object.Generation == heap.Young
}

// Allocate puts a new object in the young generation, which is where every
// allocation starts.
func (c *Collector) Allocate(label, kind string, bytes int, fields []int) (int, error) {
	id, err := c.heap.Allocate(label, kind, bytes, fields)
	if err != nil {
		return heap.Nil, err
	}
	object := c.heap.Object(id)
	object.Generation = heap.Young
	object.Age = 0
	// A fresh object can already point into the young generation, but it is young
	// itself, so the barrier has nothing to record. Its own fields are traced.
	return id, nil
}

// Store writes a reference and runs the write barrier. This is the only way a
// program should mutate a field while a generational collector is in charge.
func (c *Collector) Store(id, field, target int) error {
	if err := c.heap.Store(id, field, target); err != nil {
		return err
	}
	c.barrier(id, target)
	return nil
}

// barrier records an old object that has been made to point into the young
// generation. It is deliberately unconditional about the direction it cares
// about: old holding young is the case a minor trace cannot discover on its own.
func (c *Collector) barrier(id, target int) {
	c.barrierChecks++
	if target == heap.Nil {
		return
	}
	if c.IsOld(id) && c.IsYoung(target) {
		if !c.remembered[id] {
			c.barrierHits++
		}
		c.remembered[id] = true
	}
}

// Promote moves an object into the old generation, which is what a survivor of
// enough minor collections earns.
func (c *Collector) Promote(id int) error {
	object := c.heap.Object(id)
	if object == nil {
		return fmt.Errorf("slot %d holds nothing to promote", id)
	}
	if object.Generation == heap.Old {
		return nil
	}
	object.Generation = heap.Old
	// Promotion turns every young reference this object holds into an old-to-young
	// reference, so the barrier has to be replayed over its fields.
	for _, field := range object.Fields {
		c.barrier(id, field)
	}
	return nil
}

// Result is the outcome of one collection.
type Result struct {
	Kind          string `json:"kind"`
	Scanned       []int  `json:"scanned_roots"`
	RememberedSet []int  `json:"remembered_set"`
	Survived      []int  `json:"survived"`
	Collected     []int  `json:"collected"`
	Promoted      []int  `json:"promoted"`
	BytesBefore   int    `json:"bytes_before"`
	BytesAfter    int    `json:"bytes_after"`
	BytesFreed    int    `json:"bytes_freed"`
	YoungAfter    int    `json:"young_after"`
	OldAfter      int    `json:"old_after"`
	Explanation   string `json:"explanation"`
}

// Minor traces the young generation from the roots and the remembered set, frees
// the young objects nothing reached, ages the survivors and promotes those old
// enough.
func (c *Collector) Minor() (Result, error) {
	if err := c.heap.Validate(); err != nil {
		return Result{}, fmt.Errorf("refusing to collect an inconsistent heap: %w", err)
	}
	result := Result{
		Kind:        "minor",
		BytesBefore: c.heap.Bytes(),
		Scanned:     []int{},
		Survived:    []int{},
		Collected:   []int{},
		Promoted:    []int{},
	}
	result.RememberedSet = c.Remembered()
	sources := append([]int(nil), c.heap.Roots()...)
	sources = append(sources, result.RememberedSet...)
	result.Scanned = sources
	marks := c.traceYoung(sources)
	for _, id := range c.heap.IDs() {
		if !c.IsYoung(id) {
			continue
		}
		if marks[id] {
			result.Survived = append(result.Survived, id)
			continue
		}
		if c.heap.Object(id).Pinned {
			result.Survived = append(result.Survived, id)
			continue
		}
		result.Collected = append(result.Collected, id)
	}
	for _, id := range result.Collected {
		if err := c.heap.Free(id); err != nil {
			return Result{}, err
		}
		delete(c.remembered, id)
	}
	for _, id := range result.Survived {
		object := c.heap.Object(id)
		object.Age++
		if object.Age >= c.promotionAge {
			if err := c.Promote(id); err != nil {
				return Result{}, err
			}
			result.Promoted = append(result.Promoted, id)
		}
	}
	c.pruneRemembered()
	c.minorRuns++
	result.BytesAfter = c.heap.Bytes()
	result.BytesFreed = result.BytesBefore - result.BytesAfter
	result.YoungAfter, result.OldAfter = c.census()
	result.finalise()
	if err := c.heap.Validate(); err != nil {
		return result, fmt.Errorf("the heap is inconsistent after a minor collection: %w", err)
	}
	return result, nil
}

// traceYoung marks the young objects reachable from the given sources. An old
// object is a pass-through: its fields are followed but it is never itself a
// candidate for collection here.
func (c *Collector) traceYoung(sources []int) map[int]bool {
	marks := map[int]bool{}
	visited := map[int]bool{}
	worklist := append([]int(nil), sources...)
	for len(worklist) > 0 {
		id := worklist[len(worklist)-1]
		worklist = worklist[:len(worklist)-1]
		if id == heap.Nil || !c.heap.Occupied(id) || visited[id] {
			continue
		}
		visited[id] = true
		if c.IsYoung(id) {
			marks[id] = true
		}
		for _, field := range c.heap.Object(id).Fields {
			if field == heap.Nil || !c.heap.Occupied(field) || visited[field] {
				continue
			}
			worklist = append(worklist, field)
		}
	}
	return marks
}

// Major runs a full mark and sweep across both generations and then rebuilds the
// remembered set from scratch, because a full trace has just proved what points
// where.
func (c *Collector) Major(trace bool) (Result, error) {
	result := Result{
		Kind:        "major",
		BytesBefore: c.heap.Bytes(),
		Scanned:     append([]int(nil), c.heap.Roots()...),
		Survived:    []int{},
		Collected:   []int{},
		Promoted:    []int{},
	}
	result.RememberedSet = c.Remembered()
	swept, err := marksweep.Collect(c.heap, marksweep.Options{Trace: trace})
	if err != nil {
		return Result{}, err
	}
	result.Collected = swept.Swept
	result.Survived = swept.Retained
	for _, id := range result.Collected {
		delete(c.remembered, id)
	}
	c.RebuildRemembered()
	c.majorRuns++
	result.BytesAfter = c.heap.Bytes()
	result.BytesFreed = result.BytesBefore - result.BytesAfter
	result.YoungAfter, result.OldAfter = c.census()
	result.finalise()
	return result, nil
}

// RebuildRemembered recomputes the remembered set by scanning every old object.
// This is the expensive answer a minor collection cannot afford, and it is what the
// write barrier approximates incrementally.
func (c *Collector) RebuildRemembered() {
	c.remembered = map[int]bool{}
	for _, id := range c.heap.IDs() {
		if !c.IsOld(id) {
			continue
		}
		for _, field := range c.heap.Object(id).Fields {
			if field != heap.Nil && c.IsYoung(field) {
				c.remembered[id] = true
				break
			}
		}
	}
}

// pruneRemembered drops entries that no longer point into the young generation.
func (c *Collector) pruneRemembered() {
	for id := range c.remembered {
		if !c.heap.Occupied(id) || !c.IsOld(id) {
			delete(c.remembered, id)
			continue
		}
		keep := false
		for _, field := range c.heap.Object(id).Fields {
			if field != heap.Nil && c.IsYoung(field) {
				keep = true
				break
			}
		}
		if !keep {
			delete(c.remembered, id)
		}
	}
}

// census counts the two generations.
func (c *Collector) census() (int, int) {
	young, old := 0, 0
	for _, id := range c.heap.IDs() {
		if c.IsOld(id) {
			old++
			continue
		}
		young++
	}
	return young, old
}

// finalise writes the explanation for a completed collection.
func (r *Result) finalise() {
	r.Explanation = fmt.Sprintf("%s collection scanned %d source(s) including %d remembered old object(s), kept %d, freed %d object(s) and %d byte(s), promoted %d",
		r.Kind, len(r.Scanned), len(r.RememberedSet), len(r.Survived), len(r.Collected), r.BytesFreed, len(r.Promoted))
}

// MissingBarriers returns the old objects that point into the young generation but
// are absent from the remembered set. A correct write barrier leaves this empty at
// all times; anything in it is a live young object a minor collection would free.
func (c *Collector) MissingBarriers() []int {
	out := []int{}
	for _, id := range c.heap.IDs() {
		if !c.IsOld(id) || c.remembered[id] {
			continue
		}
		for _, field := range c.heap.Object(id).Fields {
			if field != heap.Nil && c.IsYoung(field) {
				out = append(out, id)
				break
			}
		}
	}
	return out
}

// Verify checks the invariant a generational collector shares with a full one: no
// object the roots can reach may be freed.
func (c *Collector) Verify(result Result) error {
	for _, id := range result.Collected {
		if c.heap.Occupied(id) {
			return fmt.Errorf("slot %d was collected and is still occupied", id)
		}
	}
	if err := c.heap.Validate(); err != nil {
		return err
	}
	live := c.heap.ReachableSet()
	for _, id := range c.heap.IDs() {
		if !live[id] && !c.heap.Object(id).Pinned && c.IsYoung(id) {
			return fmt.Errorf("young slot %d survived but no root reaches it", id)
		}
	}
	if missing := c.MissingBarriers(); len(missing) > 0 {
		return fmt.Errorf("old object(s) %v point into the young generation without a remembered set entry", missing)
	}
	return nil
}
