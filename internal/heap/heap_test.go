package heap

import (
	"strings"
	"testing"
)

// build makes a heap and allocates the given objects, returning their slots.
func build(t *testing.T, capacity int) *Heap {
	t.Helper()
	h, err := New(capacity)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return h
}

func alloc(t *testing.T, h *Heap, label string, bytes int, fields ...int) int {
	t.Helper()
	id, err := h.Allocate(label, "node", bytes, fields)
	if err != nil {
		t.Fatalf("Allocate(%s): %v", label, err)
	}
	return id
}

func TestNewRefusesANonPositiveCapacity(t *testing.T) {
	for _, capacity := range []int{0, -1} {
		if _, err := New(capacity); err == nil {
			t.Errorf("capacity %d must be refused", capacity)
		}
	}
	h := build(t, 4)
	if h.Capacity() != 4 || h.Live() != 0 || h.Bytes() != 0 {
		t.Fatalf("a fresh heap reports %d/%d/%d", h.Capacity(), h.Live(), h.Bytes())
	}
}

func TestAllocateFillsTheLowestFreeSlot(t *testing.T) {
	h := build(t, 3)
	first := alloc(t, h, "a", 8)
	second := alloc(t, h, "b", 8)
	if first != 0 || second != 1 {
		t.Fatalf("slots = %d and %d, want 0 and 1", first, second)
	}
	if err := h.Free(first); err != nil {
		t.Fatalf("Free: %v", err)
	}
	third := alloc(t, h, "c", 8)
	if third != 0 {
		t.Fatalf("slot = %d, want the freed slot 0", third)
	}
}

func TestAllocateRefusesBadRequests(t *testing.T) {
	h := build(t, 2)
	if _, err := h.Allocate("  ", "node", 8, nil); err == nil {
		t.Error("an object without a label must be refused")
	}
	if _, err := h.Allocate("a", "node", -1, nil); err == nil {
		t.Error("a negative size must be refused")
	}
	if _, err := h.Allocate("a", "node", 8, []int{5}); err == nil {
		t.Error("a field pointing at an empty slot must be refused")
	}
	alloc(t, h, "a", 8)
	alloc(t, h, "b", 8)
	if _, err := h.Allocate("c", "node", 8, nil); err == nil {
		t.Error("a full heap must refuse an allocation")
	}
}

func TestAllocateCopiesTheFieldList(t *testing.T) {
	h := build(t, 4)
	target := alloc(t, h, "target", 8)
	fields := []int{target}
	id := alloc(t, h, "holder", 8, fields...)
	fields[0] = Nil
	if got, err := h.Load(id, 0); err != nil || got != target {
		t.Fatalf("field = %d (err %v); Allocate kept a reference to the caller slice", got, err)
	}
}

func TestStoreAndLoad(t *testing.T) {
	h := build(t, 4)
	target := alloc(t, h, "target", 8)
	holder := alloc(t, h, "holder", 8, Nil)
	if err := h.Store(holder, 0, target); err != nil {
		t.Fatalf("Store: %v", err)
	}
	got, err := h.Load(holder, 0)
	if err != nil || got != target {
		t.Fatalf("Load = %d, %v", got, err)
	}
	if err := h.Store(holder, 1, target); err == nil {
		t.Error("storing into a field the object does not have must be refused")
	}
	if err := h.Store(holder, 0, 3); err == nil {
		t.Error("storing an empty slot must be refused")
	}
	if err := h.Store(9, 0, target); err == nil {
		t.Error("storing into an empty slot must be refused")
	}
	if _, err := h.Load(holder, -1); err == nil {
		t.Error("loading a negative field must be refused")
	}
	if _, err := h.Load(9, 0); err == nil {
		t.Error("loading from an empty slot must be refused")
	}
	if err := h.Store(holder, 0, Nil); err != nil {
		t.Fatalf("storing nil must be allowed: %v", err)
	}
}

func TestRootsAreNamedAndOrdered(t *testing.T) {
	h := build(t, 4)
	a := alloc(t, h, "a", 8)
	b := alloc(t, h, "b", 8)
	if err := h.AddRoot("zeta", b); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	if err := h.AddRoot("alpha", a); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	if names := h.RootNames(); strings.Join(names, ",") != "alpha,zeta" {
		t.Fatalf("root names = %v, want alphabetical order", names)
	}
	if roots := h.Roots(); len(roots) != 2 || roots[0] != a || roots[1] != b {
		t.Fatalf("roots = %v, want the slots in root name order", roots)
	}
	if err := h.AddRoot("", a); err == nil {
		t.Error("a root without a name must be refused")
	}
	if err := h.AddRoot("ghost", 3); err == nil {
		t.Error("a root pointing at an empty slot must be refused")
	}
	if err := h.DropRoot("absent"); err == nil {
		t.Error("dropping a root that does not exist must be refused")
	}
	if err := h.DropRoot("zeta"); err != nil {
		t.Fatalf("DropRoot: %v", err)
	}
	if _, ok := h.Root("zeta"); ok {
		t.Error("the dropped root must be gone")
	}
}

func TestRootsDeduplicatesSharedSlots(t *testing.T) {
	h := build(t, 4)
	a := alloc(t, h, "a", 8)
	if err := h.AddRoot("one", a); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	if err := h.AddRoot("two", a); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	if roots := h.Roots(); len(roots) != 1 {
		t.Fatalf("roots = %v, want one slot", roots)
	}
	if names := h.RootsPointingAt(a); strings.Join(names, ",") != "one,two" {
		t.Fatalf("RootsPointingAt = %v", names)
	}
	if got := h.RootReferences(a); got != 2 {
		t.Errorf("RootReferences = %d, want 2", got)
	}
}

func TestReachabilityFollowsFieldsInOrder(t *testing.T) {
	h := build(t, 8)
	leaf := alloc(t, h, "leaf", 4)
	left := alloc(t, h, "left", 8, leaf, Nil)
	right := alloc(t, h, "right", 8, leaf, Nil)
	root := alloc(t, h, "root", 8, left, right)
	orphan := alloc(t, h, "orphan", 8, Nil)
	if err := h.AddRoot("stack", root); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	order := h.Reachable()
	want := []int{root, left, right, leaf}
	if len(order) != len(want) {
		t.Fatalf("reachable = %v, want %v", order, want)
	}
	for index := range want {
		if order[index] != want[index] {
			t.Fatalf("reachable = %v, want breadth first order %v", order, want)
		}
	}
	if unreachable := h.Unreachable(); len(unreachable) != 1 || unreachable[0] != orphan {
		t.Fatalf("unreachable = %v, want the orphan", unreachable)
	}
	set := h.ReachableSet()
	if !set[leaf] || set[orphan] {
		t.Fatalf("reachable set = %v", set)
	}
}

func TestReferrersAndInternalReferences(t *testing.T) {
	h := build(t, 8)
	leaf := alloc(t, h, "leaf", 4)
	left := alloc(t, h, "left", 8, leaf, leaf)
	right := alloc(t, h, "right", 8, leaf, Nil)
	referrers := h.Referrers(leaf)
	if len(referrers) != 2 || referrers[0] != left || referrers[1] != right {
		t.Fatalf("Referrers = %v, want both holders once each", referrers)
	}
	if got := h.InternalReferences(leaf); got != 3 {
		t.Fatalf("InternalReferences = %d, want 3 counting the duplicate field", got)
	}
}

func TestPathsFindsAShortestRoute(t *testing.T) {
	h := build(t, 8)
	deep := alloc(t, h, "deep", 4)
	middle := alloc(t, h, "middle", 8, deep)
	root := alloc(t, h, "root", 8, middle, deep)
	if err := h.AddRoot("stack", root); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	path := h.Paths(deep)
	if len(path) != 2 || path[0] != root || path[1] != deep {
		t.Fatalf("path = %v, want the direct route", path)
	}
	if h.Paths(middle)[0] != root {
		t.Errorf("a path must start at a rooted slot")
	}
	orphan := alloc(t, h, "orphan", 8)
	if h.Paths(orphan) != nil {
		t.Error("an unreachable slot has no path")
	}
	if h.Paths(99) != nil {
		t.Error("an empty slot has no path")
	}
}

func TestCyclesAreReportedOnceFromTheirLowestSlot(t *testing.T) {
	h := build(t, 8)
	a := alloc(t, h, "a", 8, Nil)
	b := alloc(t, h, "b", 8, a)
	if err := h.Store(a, 0, b); err != nil {
		t.Fatalf("Store: %v", err)
	}
	self := alloc(t, h, "self", 8, Nil)
	if err := h.Store(self, 0, self); err != nil {
		t.Fatalf("Store: %v", err)
	}
	cycles := h.Cycles()
	if len(cycles) != 2 {
		t.Fatalf("cycles = %v, want two", cycles)
	}
	for _, cycle := range cycles {
		lowest := cycle[0]
		for _, id := range cycle {
			if id < lowest {
				t.Fatalf("cycle %v does not start at its lowest slot", cycle)
			}
		}
	}
	if got := h.Snapshot().Cycles; got != 2 {
		t.Errorf("the snapshot reports %d cycle(s), want 2", got)
	}
}

func TestAcyclicHeapHasNoCycles(t *testing.T) {
	h := build(t, 8)
	leaf := alloc(t, h, "leaf", 4)
	alloc(t, h, "holder", 8, leaf, leaf)
	if cycles := h.Cycles(); len(cycles) != 0 {
		t.Fatalf("cycles = %v, want none", cycles)
	}
}

func TestCloneIsIndependent(t *testing.T) {
	h := build(t, 8)
	target := alloc(t, h, "target", 8)
	holder := alloc(t, h, "holder", 8, target)
	if err := h.AddRoot("stack", holder); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	clone := h.Clone()
	if err := clone.Store(holder, 0, Nil); err != nil {
		t.Fatalf("Store: %v", err)
	}
	if err := clone.DropRoot("stack"); err != nil {
		t.Fatalf("DropRoot: %v", err)
	}
	if err := clone.Free(target); err != nil {
		t.Fatalf("Free: %v", err)
	}
	if got, _ := h.Load(holder, 0); got != target {
		t.Fatalf("the clone shares fields with the original: %d", got)
	}
	if _, ok := h.Root("stack"); !ok {
		t.Error("the clone shares roots with the original")
	}
	if !h.Occupied(target) {
		t.Error("the clone shares slots with the original")
	}
}

func TestObjectCloneCopiesFields(t *testing.T) {
	object := &Object{ID: 1, Label: "a", Fields: []int{2, 3}}
	clone := object.Clone()
	clone.Fields[0] = Nil
	if object.Fields[0] != 2 {
		t.Fatal("Object.Clone shares its field slice")
	}
	var absent *Object
	if absent.Clone() != nil {
		t.Error("cloning nothing gives nothing")
	}
	if !strings.Contains(object.Describe(), "#1 a") {
		t.Errorf("Describe = %q", object.Describe())
	}
	if absent.Describe() != "<free>" {
		t.Errorf("Describe of nothing = %q", absent.Describe())
	}
	if !strings.Contains((&Object{Fields: []int{Nil}}).Describe(), "nil") {
		t.Error("a nil field must render as nil")
	}
}

func TestFreeAndOccupied(t *testing.T) {
	h := build(t, 4)
	id := alloc(t, h, "a", 8)
	if !h.Occupied(id) || h.Object(id) == nil {
		t.Fatal("the allocated slot must be occupied")
	}
	if err := h.Free(id); err != nil {
		t.Fatalf("Free: %v", err)
	}
	if h.Occupied(id) || h.Object(id) != nil {
		t.Fatal("the freed slot must be empty")
	}
	if err := h.Free(id); err == nil {
		t.Error("freeing an empty slot must be refused")
	}
	if h.Occupied(-1) || h.Occupied(99) {
		t.Error("slots outside the heap are never occupied")
	}
}

func TestValidateCatchesDanglingReferences(t *testing.T) {
	h := build(t, 8)
	target := alloc(t, h, "target", 8)
	alloc(t, h, "holder", 8, target)
	if err := h.Validate(); err != nil {
		t.Fatalf("a sound heap must validate: %v", err)
	}
	// Freeing the target behind the holder's back is exactly what a broken sweep
	// does, and the invariant check has to notice.
	h.slots[target] = nil
	err := h.Validate()
	if err == nil {
		t.Fatal("a dangling field must be reported")
	}
	if !strings.Contains(err.Error(), "dangles") {
		t.Errorf("error = %v", err)
	}
}

func TestValidateCatchesDanglingRootsAndMisplacedObjects(t *testing.T) {
	h := build(t, 8)
	id := alloc(t, h, "a", 8)
	if err := h.AddRoot("stack", id); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	h.slots[id] = nil
	if err := h.Validate(); err == nil || !strings.Contains(err.Error(), "root") {
		t.Fatalf("a dangling root must be reported, got %v", err)
	}
	h = build(t, 8)
	id = alloc(t, h, "a", 8)
	h.slots[id].ID = 5
	if err := h.Validate(); err == nil || !strings.Contains(err.Error(), "claiming id") {
		t.Fatalf("a misplaced object must be reported, got %v", err)
	}
	h = build(t, 8)
	id = alloc(t, h, "a", 8)
	h.slots[id].Bytes = -1
	if err := h.Validate(); err == nil || !strings.Contains(err.Error(), "negative size") {
		t.Fatalf("a negative size must be reported, got %v", err)
	}
	h = build(t, 8)
	id = alloc(t, h, "a", 8, Nil)
	h.slots[id].Fields[0] = 99
	if err := h.Validate(); err == nil || !strings.Contains(err.Error(), "outside the heap") {
		t.Fatalf("a field pointing outside the heap must be reported, got %v", err)
	}
}

func TestSnapshotCountsEverything(t *testing.T) {
	h := build(t, 8)
	young := alloc(t, h, "young", 10)
	old := alloc(t, h, "old", 20)
	h.Object(old).Generation = Old
	alloc(t, h, "orphan", 30)
	if err := h.AddRoot("stack", young); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	stats := h.Snapshot()
	if stats.Capacity != 8 || stats.Live != 3 || stats.Free != 5 {
		t.Fatalf("snapshot = %+v", stats)
	}
	if stats.Bytes != 60 || stats.Roots != 1 {
		t.Fatalf("snapshot = %+v", stats)
	}
	if stats.Reachable != 1 || stats.Unreachable != 2 {
		t.Fatalf("snapshot = %+v", stats)
	}
	if stats.Young != 2 || stats.Old != 1 {
		t.Fatalf("snapshot = %+v", stats)
	}
}

func TestGenerationRendersItsName(t *testing.T) {
	if Young.String() != "young" || Old.String() != "old" {
		t.Fatalf("generations render as %q and %q", Young.String(), Old.String())
	}
	if Generation(7).String() != "young" {
		t.Error("an unknown generation renders as young")
	}
}

func TestIDsAreIncreasing(t *testing.T) {
	h := build(t, 4)
	a := alloc(t, h, "a", 8)
	b := alloc(t, h, "b", 8)
	c := alloc(t, h, "c", 8)
	if err := h.Free(b); err != nil {
		t.Fatalf("Free: %v", err)
	}
	ids := h.IDs()
	if len(ids) != 2 || ids[0] != a || ids[1] != c {
		t.Fatalf("IDs = %v, want the occupied slots in order", ids)
	}
}
