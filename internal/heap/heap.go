// Package heap holds the object graph every collector in Reclaimer works on.
//
// An object lives in a numbered slot and carries a fixed list of reference
// fields, each of which either names another slot or is nil. Roots are named
// rather than anonymous, because a collector that cannot say which root kept an
// object alive cannot be debugged. Nothing here is concurrent and nothing reads a
// clock: a traversal visits roots in name order and fields in index order, so the
// same heap always produces the same answer.
package heap

import (
	"fmt"
	"sort"
	"strings"
)

// Nil is the field value that references nothing.
const Nil = -1

// Generation names the age group an object belongs to.
type Generation int

// The two generations a generational collector distinguishes.
const (
	Young Generation = 0
	Old   Generation = 1
)

// String renders a generation for reports.
func (g Generation) String() string {
	if g == Old {
		return "old"
	}
	return "young"
}

// Object is one heap cell.
type Object struct {
	ID         int        `json:"id"`
	Label      string     `json:"label"`
	Kind       string     `json:"kind"`
	Bytes      int        `json:"bytes"`
	Fields     []int      `json:"fields"`
	Generation Generation `json:"generation"`
	Age        int        `json:"age"`
	Pinned     bool       `json:"pinned,omitempty"`
}

// Clone returns an independent copy of the object, including its field list.
func (o *Object) Clone() *Object {
	if o == nil {
		return nil
	}
	out := *o
	out.Fields = append([]int(nil), o.Fields...)
	return &out
}

// Describe renders one object as a single line.
func (o *Object) Describe() string {
	if o == nil {
		return "<free>"
	}
	fields := make([]string, 0, len(o.Fields))
	for _, field := range o.Fields {
		if field == Nil {
			fields = append(fields, "nil")
			continue
		}
		fields = append(fields, fmt.Sprintf("#%d", field))
	}
	return fmt.Sprintf("#%d %s (%s, %d bytes, %s, age %d) -> [%s]",
		o.ID, o.Label, o.Kind, o.Bytes, o.Generation, o.Age, strings.Join(fields, ", "))
}

// Heap is a fixed-capacity slot table with named roots.
type Heap struct {
	slots []*Object
	roots map[string]int
}

// New returns an empty heap with room for capacity slots.
func New(capacity int) (*Heap, error) {
	if capacity <= 0 {
		return nil, fmt.Errorf("heap capacity must be positive, got %d", capacity)
	}
	return &Heap{slots: make([]*Object, capacity), roots: map[string]int{}}, nil
}

// Capacity is the number of slots the heap holds.
func (h *Heap) Capacity() int { return len(h.slots) }

// Live is the number of occupied slots.
func (h *Heap) Live() int {
	count := 0
	for _, object := range h.slots {
		if object != nil {
			count++
		}
	}
	return count
}

// Bytes is the total size of the occupied slots.
func (h *Heap) Bytes() int {
	total := 0
	for _, object := range h.slots {
		if object != nil {
			total += object.Bytes
		}
	}
	return total
}

// Occupied reports whether a slot holds an object.
func (h *Heap) Occupied(id int) bool {
	return id >= 0 && id < len(h.slots) && h.slots[id] != nil
}

// Object returns the object in a slot, or nil when the slot is free.
func (h *Heap) Object(id int) *Object {
	if !h.Occupied(id) {
		return nil
	}
	return h.slots[id]
}

// IDs returns every occupied slot in increasing order.
func (h *Heap) IDs() []int {
	out := make([]int, 0, len(h.slots))
	for id, object := range h.slots {
		if object != nil {
			out = append(out, id)
		}
	}
	return out
}

// Allocate puts a new object in the lowest free slot. The field list is copied,
// so the caller keeps ownership of its own slice.
func (h *Heap) Allocate(label, kind string, bytes int, fields []int) (int, error) {
	if strings.TrimSpace(label) == "" {
		return Nil, fmt.Errorf("an object needs a label")
	}
	if bytes < 0 {
		return Nil, fmt.Errorf("object %q cannot have a negative size", label)
	}
	for _, field := range fields {
		if field == Nil {
			continue
		}
		if !h.Occupied(field) {
			return Nil, fmt.Errorf("object %q references slot %d, which holds nothing", label, field)
		}
	}
	for id, slot := range h.slots {
		if slot != nil {
			continue
		}
		h.slots[id] = &Object{
			ID:     id,
			Label:  label,
			Kind:   kind,
			Bytes:  bytes,
			Fields: append([]int(nil), fields...),
		}
		return id, nil
	}
	return Nil, fmt.Errorf("heap is full: all %d slot(s) are occupied", len(h.slots))
}

// Free empties a slot.
func (h *Heap) Free(id int) error {
	if !h.Occupied(id) {
		return fmt.Errorf("slot %d holds nothing to free", id)
	}
	h.slots[id] = nil
	return nil
}

// Store writes a reference into a field.
func (h *Heap) Store(id, field, target int) error {
	object := h.Object(id)
	if object == nil {
		return fmt.Errorf("slot %d holds nothing to store into", id)
	}
	if field < 0 || field >= len(object.Fields) {
		return fmt.Errorf("object #%d has %d field(s), cannot store into field %d", id, len(object.Fields), field)
	}
	if target != Nil && !h.Occupied(target) {
		return fmt.Errorf("cannot store slot %d into #%d field %d: the target holds nothing", target, id, field)
	}
	object.Fields[field] = target
	return nil
}

// Load reads a reference out of a field.
func (h *Heap) Load(id, field int) (int, error) {
	object := h.Object(id)
	if object == nil {
		return Nil, fmt.Errorf("slot %d holds nothing to load from", id)
	}
	if field < 0 || field >= len(object.Fields) {
		return Nil, fmt.Errorf("object #%d has %d field(s), cannot load field %d", id, len(object.Fields), field)
	}
	return object.Fields[field], nil
}

// AddRoot binds a named root to a slot.
func (h *Heap) AddRoot(name string, id int) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("a root needs a name")
	}
	if !h.Occupied(id) {
		return fmt.Errorf("root %q cannot point at slot %d, which holds nothing", name, id)
	}
	h.roots[name] = id
	return nil
}

// DropRoot removes a named root.
func (h *Heap) DropRoot(name string) error {
	if _, ok := h.roots[name]; !ok {
		return fmt.Errorf("there is no root named %q", name)
	}
	delete(h.roots, name)
	return nil
}

// RootNames returns the root names in order.
func (h *Heap) RootNames() []string {
	out := make([]string, 0, len(h.roots))
	for name := range h.roots {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Root returns the slot a named root points at.
func (h *Heap) Root(name string) (int, bool) {
	id, ok := h.roots[name]
	return id, ok
}

// Roots returns the rooted slots in root name order, with duplicates removed and
// the first name that reached each slot preserved.
func (h *Heap) Roots() []int {
	seen := map[int]bool{}
	out := make([]int, 0, len(h.roots))
	for _, name := range h.RootNames() {
		id := h.roots[name]
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// RootsPointingAt returns the names of every root bound to a slot.
func (h *Heap) RootsPointingAt(id int) []string {
	out := []string{}
	for _, name := range h.RootNames() {
		if h.roots[name] == id {
			out = append(out, name)
		}
	}
	return out
}

// Clone returns a deep copy of the heap, including its roots.
func (h *Heap) Clone() *Heap {
	out := &Heap{slots: make([]*Object, len(h.slots)), roots: make(map[string]int, len(h.roots))}
	for id, object := range h.slots {
		out.slots[id] = object.Clone()
	}
	for name, id := range h.roots {
		out.roots[name] = id
	}
	return out
}

// Reachable returns the slots reachable from the roots, in the order a breadth
// first traversal from the ordered roots visits them.
func (h *Heap) Reachable() []int {
	visited := make([]bool, len(h.slots))
	order := make([]int, 0, len(h.slots))
	queue := append([]int(nil), h.Roots()...)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if id == Nil || !h.Occupied(id) || visited[id] {
			continue
		}
		visited[id] = true
		order = append(order, id)
		for _, field := range h.slots[id].Fields {
			if field == Nil || !h.Occupied(field) || visited[field] {
				continue
			}
			queue = append(queue, field)
		}
	}
	return order
}

// ReachableSet returns reachability as a lookup table.
func (h *Heap) ReachableSet() map[int]bool {
	out := make(map[int]bool, len(h.slots))
	for _, id := range h.Reachable() {
		out[id] = true
	}
	return out
}

// Unreachable returns the occupied slots the roots cannot reach, in increasing
// slot order.
func (h *Heap) Unreachable() []int {
	live := h.ReachableSet()
	out := []int{}
	for _, id := range h.IDs() {
		if !live[id] {
			out = append(out, id)
		}
	}
	return out
}

// Referrers returns the occupied slots holding a reference to a slot.
func (h *Heap) Referrers(id int) []int {
	out := []int{}
	for _, candidate := range h.IDs() {
		for _, field := range h.slots[candidate].Fields {
			if field == id {
				out = append(out, candidate)
				break
			}
		}
	}
	return out
}

// InternalReferences counts the references to a slot coming from occupied slots,
// counting a field twice when an object points at the same slot twice.
func (h *Heap) InternalReferences(id int) int {
	count := 0
	for _, candidate := range h.IDs() {
		for _, field := range h.slots[candidate].Fields {
			if field == id {
				count++
			}
		}
	}
	return count
}

// RootReferences counts the named roots bound to a slot.
func (h *Heap) RootReferences(id int) int {
	count := 0
	for _, bound := range h.roots {
		if bound == id {
			count++
		}
	}
	return count
}

// Paths returns one shortest reference path from a root to a slot, or nil when the
// slot is unreachable. The path starts at a rooted slot and ends at the target.
func (h *Heap) Paths(target int) []int {
	if !h.Occupied(target) {
		return nil
	}
	parent := make([]int, len(h.slots))
	for index := range parent {
		parent[index] = Nil
	}
	visited := make([]bool, len(h.slots))
	queue := []int{}
	for _, id := range h.Roots() {
		if !h.Occupied(id) || visited[id] {
			continue
		}
		visited[id] = true
		queue = append(queue, id)
	}
	found := false
	for len(queue) > 0 && !found {
		id := queue[0]
		queue = queue[1:]
		if id == target {
			found = true
			break
		}
		for _, field := range h.slots[id].Fields {
			if field == Nil || !h.Occupied(field) || visited[field] {
				continue
			}
			visited[field] = true
			parent[field] = id
			queue = append(queue, field)
		}
	}
	if !visited[target] {
		return nil
	}
	path := []int{target}
	for cursor := parent[target]; cursor != Nil; cursor = parent[cursor] {
		path = append(path, cursor)
	}
	for left, right := 0, len(path)-1; left < right; left, right = left+1, right-1 {
		path[left], path[right] = path[right], path[left]
	}
	return path
}

// Cycles returns the reference cycles among the occupied slots, each reported once
// with its lowest slot first and the whole set ordered by that slot.
func (h *Heap) Cycles() [][]int {
	state := make([]int, len(h.slots))
	stack := []int{}
	found := [][]int{}
	seen := map[string]bool{}
	var visit func(id int)
	visit = func(id int) {
		state[id] = 1
		stack = append(stack, id)
		for _, field := range h.slots[id].Fields {
			if field == Nil || !h.Occupied(field) {
				continue
			}
			switch state[field] {
			case 0:
				visit(field)
			case 1:
				cycle := extractCycle(stack, field)
				if cycle == nil {
					continue
				}
				key := renderPath(cycle)
				if seen[key] {
					continue
				}
				seen[key] = true
				found = append(found, cycle)
			}
		}
		stack = stack[:len(stack)-1]
		state[id] = 2
	}
	for _, id := range h.IDs() {
		if state[id] == 0 {
			visit(id)
		}
	}
	sort.SliceStable(found, func(a, b int) bool { return renderPath(found[a]) < renderPath(found[b]) })
	return found
}

// extractCycle rotates the traversal stack so the cycle starts at its lowest slot.
func extractCycle(stack []int, target int) []int {
	start := -1
	for index, id := range stack {
		if id == target {
			start = index
			break
		}
	}
	if start < 0 {
		return nil
	}
	cycle := append([]int(nil), stack[start:]...)
	lowest := 0
	for index := range cycle {
		if cycle[index] < cycle[lowest] {
			lowest = index
		}
	}
	rotated := append(append([]int(nil), cycle[lowest:]...), cycle[:lowest]...)
	return rotated
}

// renderPath renders a slot list as a stable key.
func renderPath(ids []int) string {
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, fmt.Sprintf("%d", id))
	}
	return strings.Join(parts, "->")
}

// Validate checks the heap invariants: every field points at an occupied slot or
// nothing, every root points at an occupied slot, and every object sits in the
// slot it claims.
func (h *Heap) Validate() error {
	problems := []string{}
	for id, object := range h.slots {
		if object == nil {
			continue
		}
		if object.ID != id {
			problems = append(problems, fmt.Sprintf("slot %d holds an object claiming id %d", id, object.ID))
		}
		if object.Bytes < 0 {
			problems = append(problems, fmt.Sprintf("#%d has a negative size", id))
		}
		for index, field := range object.Fields {
			if field == Nil {
				continue
			}
			if field < 0 || field >= len(h.slots) {
				problems = append(problems, fmt.Sprintf("#%d field %d points outside the heap", id, index))
				continue
			}
			if h.slots[field] == nil {
				problems = append(problems, fmt.Sprintf("#%d field %d dangles at freed slot %d", id, index, field))
			}
		}
	}
	for _, name := range h.RootNames() {
		id := h.roots[name]
		if !h.Occupied(id) {
			problems = append(problems, fmt.Sprintf("root %q dangles at freed slot %d", name, id))
		}
	}
	if len(problems) == 0 {
		return nil
	}
	sort.Strings(problems)
	return fmt.Errorf("%s", strings.Join(problems, "; "))
}

// Stats is a snapshot of heap occupancy.
type Stats struct {
	Capacity    int `json:"capacity"`
	Live        int `json:"live_objects"`
	Free        int `json:"free_slots"`
	Bytes       int `json:"live_bytes"`
	Roots       int `json:"roots"`
	Reachable   int `json:"reachable_objects"`
	Unreachable int `json:"unreachable_objects"`
	Young       int `json:"young_objects"`
	Old         int `json:"old_objects"`
	Cycles      int `json:"cycles"`
}

// Snapshot summarises the heap.
func (h *Heap) Snapshot() Stats {
	stats := Stats{Capacity: len(h.slots), Roots: len(h.roots)}
	for _, id := range h.IDs() {
		stats.Live++
		stats.Bytes += h.slots[id].Bytes
		if h.slots[id].Generation == Old {
			stats.Old++
		} else {
			stats.Young++
		}
	}
	stats.Free = stats.Capacity - stats.Live
	stats.Reachable = len(h.Reachable())
	stats.Unreachable = stats.Live - stats.Reachable
	stats.Cycles = len(h.Cycles())
	return stats
}
