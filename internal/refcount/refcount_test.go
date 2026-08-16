package refcount

import (
	"testing"

	"Reclaimer/internal/heap"
)

func build(t *testing.T, capacity int) *heap.Heap {
	t.Helper()
	h, err := heap.New(capacity)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return h
}

func alloc(t *testing.T, h *heap.Heap, label string, bytes int, fields ...int) int {
	t.Helper()
	id, err := h.Allocate(label, "node", bytes, fields)
	if err != nil {
		t.Fatalf("Allocate(%s): %v", label, err)
	}
	return id
}

// chain is a rooted chain plus an unrooted cycle plus one loner.
func chain(t *testing.T) (*heap.Heap, map[string]int) {
	t.Helper()
	h := build(t, 16)
	slots := map[string]int{}
	slots["tail"] = alloc(t, h, "tail", 10)
	slots["head"] = alloc(t, h, "head", 10, slots["tail"])
	slots["a"] = alloc(t, h, "a", 20, heap.Nil)
	slots["b"] = alloc(t, h, "b", 20, slots["a"])
	if err := h.Store(slots["a"], 0, slots["b"]); err != nil {
		t.Fatalf("Store: %v", err)
	}
	slots["loner"] = alloc(t, h, "loner", 50)
	if err := h.AddRoot("stack", slots["head"]); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	return h, slots
}

func TestComputeCountsRootsAndFields(t *testing.T) {
	h, slots := chain(t)
	counts := Compute(h)
	if counts[slots["head"]] != 1 {
		t.Errorf("head count = %d, want 1 from its root", counts[slots["head"]])
	}
	if counts[slots["tail"]] != 1 {
		t.Errorf("tail count = %d, want 1 from the head", counts[slots["tail"]])
	}
	if counts[slots["a"]] != 1 || counts[slots["b"]] != 1 {
		t.Errorf("cycle counts = %d and %d, want 1 each", counts[slots["a"]], counts[slots["b"]])
	}
	if counts[slots["loner"]] != 0 {
		t.Errorf("loner count = %d, want 0", counts[slots["loner"]])
	}
	if zero := counts.Zero(); len(zero) != 1 || zero[0] != slots["loner"] {
		t.Errorf("Zero = %v, want the loner", zero)
	}
	if sorted := counts.Sorted(); len(sorted) != 5 {
		t.Errorf("Sorted = %v, want every occupied slot", sorted)
	}
}

func TestDuplicateFieldsCountTwice(t *testing.T) {
	h := build(t, 8)
	target := alloc(t, h, "target", 10)
	alloc(t, h, "holder", 10, target, target)
	if got := Compute(h)[target]; got != 2 {
		t.Fatalf("count = %d, want 2 for two fields pointing at the same slot", got)
	}
}

func TestCollectFreesWhatCountingCanReach(t *testing.T) {
	h, slots := chain(t)
	result, err := Collect(h, Options{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(result.Freed) != 1 || result.Freed[0] != slots["loner"] {
		t.Fatalf("freed %v, want the loner", result.Freed)
	}
	if result.BytesFreed != 50 {
		t.Fatalf("freed %d byte(s), want 50", result.BytesFreed)
	}
	// The cycle is the whole point: counting alone cannot see it.
	if len(result.Leaked) != 2 {
		t.Fatalf("leaked %v, want both cycle members", result.Leaked)
	}
	if len(result.Cycles) != 1 {
		t.Fatalf("cycles = %v, want one", result.Cycles)
	}
	if result.Explanation == "" {
		t.Error("a result must explain itself")
	}
}

func TestDroppingARootCascadesThroughAChain(t *testing.T) {
	h, slots := chain(t)
	result, err := Drop(h, "stack", Options{})
	if err != nil {
		t.Fatalf("Drop: %v", err)
	}
	if h.Occupied(slots["head"]) || h.Occupied(slots["tail"]) {
		t.Fatal("releasing the head must free the whole chain")
	}
	if len(result.Freed) != 3 {
		t.Fatalf("freed %v, want the chain and the loner", result.Freed)
	}
	if _, err := Drop(h, "absent", Options{}); err == nil {
		t.Error("dropping a root that does not exist must be refused")
	}
}

func TestCycleCollectorReclaimsTheCycle(t *testing.T) {
	h, slots := chain(t)
	result, err := Collect(h, Options{CollectCycles: true})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(result.Cyclic) != 2 {
		t.Fatalf("cyclic = %v, want both members", result.Cyclic)
	}
	if h.Occupied(slots["a"]) || h.Occupied(slots["b"]) {
		t.Fatal("the cycle must be gone")
	}
	if len(result.Leaked) != 0 {
		t.Fatalf("leaked = %v, want nothing", result.Leaked)
	}
	if !h.Occupied(slots["head"]) || !h.Occupied(slots["tail"]) {
		t.Fatal("the rooted chain must survive")
	}
	if err := Verify(h); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestACycleHeldFromOutsideIsNotReclaimed(t *testing.T) {
	h := build(t, 8)
	a := alloc(t, h, "a", 10, heap.Nil)
	b := alloc(t, h, "b", 10, a)
	if err := h.Store(a, 0, b); err != nil {
		t.Fatalf("Store: %v", err)
	}
	if err := h.AddRoot("stack", a); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	result, err := Collect(h, Options{CollectCycles: true})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(result.Cyclic) != 0 {
		t.Fatalf("cyclic = %v; a rooted cycle is not garbage", result.Cyclic)
	}
	if !h.Occupied(a) || !h.Occupied(b) {
		t.Fatal("a rooted cycle must survive")
	}
}

func TestACycleReachedFromLiveDataIsNotReclaimed(t *testing.T) {
	h := build(t, 8)
	a := alloc(t, h, "a", 10, heap.Nil)
	b := alloc(t, h, "b", 10, a)
	if err := h.Store(a, 0, b); err != nil {
		t.Fatalf("Store: %v", err)
	}
	holder := alloc(t, h, "holder", 10, a)
	if err := h.AddRoot("stack", holder); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	if _, err := Collect(h, Options{CollectCycles: true}); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if !h.Occupied(a) || !h.Occupied(b) {
		t.Fatal("a cycle reachable from live data must survive")
	}
}

func TestTwoIndependentCyclesAreBothReclaimed(t *testing.T) {
	h := build(t, 12)
	a := alloc(t, h, "a", 10, heap.Nil)
	b := alloc(t, h, "b", 10, a)
	if err := h.Store(a, 0, b); err != nil {
		t.Fatalf("Store: %v", err)
	}
	c := alloc(t, h, "c", 10, heap.Nil)
	d := alloc(t, h, "d", 10, c)
	if err := h.Store(c, 0, d); err != nil {
		t.Fatalf("Store: %v", err)
	}
	result, err := Collect(h, Options{CollectCycles: true})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(result.Cyclic) != 4 {
		t.Fatalf("cyclic = %v, want all four members", result.Cyclic)
	}
	if h.Live() != 0 {
		t.Fatalf("%d object(s) survived", h.Live())
	}
}

func TestASelfReferenceIsACycle(t *testing.T) {
	h := build(t, 8)
	self := alloc(t, h, "self", 10, heap.Nil)
	if err := h.Store(self, 0, self); err != nil {
		t.Fatalf("Store: %v", err)
	}
	plain, err := Collect(h, Options{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(plain.Leaked) != 1 {
		t.Fatalf("leaked = %v, want the self reference", plain.Leaked)
	}
	result, err := Collect(h, Options{CollectCycles: true})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(result.Cyclic) != 1 || h.Occupied(self) {
		t.Fatalf("cyclic = %v, occupied = %t", result.Cyclic, h.Occupied(self))
	}
}

func TestPinnedObjectsAreNeverReclaimed(t *testing.T) {
	h := build(t, 8)
	pinned := alloc(t, h, "pinned", 10)
	h.Object(pinned).Pinned = true
	result, err := Collect(h, Options{CollectCycles: true})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(result.Freed) != 0 || !h.Occupied(pinned) {
		t.Fatalf("freed = %v; a pinned object stays", result.Freed)
	}
	if err := Verify(h); err != nil {
		t.Fatalf("Verify must tolerate a pinned object with no references: %v", err)
	}
}

func TestFreeingClearsDanglingFieldsInSurvivors(t *testing.T) {
	h := build(t, 8)
	dying := alloc(t, h, "dying", 10)
	survivor := alloc(t, h, "survivor", 10, dying)
	if err := h.AddRoot("stack", survivor); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	// The survivor is rooted, so removing its reference by hand leaves the target at
	// zero and the field pointing at a slot that is about to be freed.
	if err := h.Store(survivor, 0, heap.Nil); err != nil {
		t.Fatalf("Store: %v", err)
	}
	if _, err := Collect(h, Options{}); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if h.Occupied(dying) {
		t.Fatal("the released object must be freed")
	}
	if err := h.Validate(); err != nil {
		t.Fatalf("the heap must stay consistent: %v", err)
	}
}

func TestCollectRefusesNothingAndAnInconsistentHeap(t *testing.T) {
	if _, err := Collect(nil, Options{}); err == nil {
		t.Error("a reclamation needs a heap")
	}
	h := build(t, 8)
	target := alloc(t, h, "target", 10)
	alloc(t, h, "holder", 10, target)
	if err := h.Free(target); err != nil {
		t.Fatalf("Free: %v", err)
	}
	if _, err := Collect(h, Options{}); err == nil {
		t.Fatal("an inconsistent heap must be refused")
	}
}

func TestVerifyCatchesAnOccupiedSlotWithNoReferences(t *testing.T) {
	h := build(t, 8)
	alloc(t, h, "loner", 10)
	if err := Verify(h); err == nil {
		t.Fatal("an object with a count of zero must not be occupied")
	}
}

func TestVerifyAcceptsARootedHeap(t *testing.T) {
	h := build(t, 8)
	id := alloc(t, h, "a", 10)
	if err := h.AddRoot("stack", id); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	if err := Verify(h); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestEmptyHeapReclaimsNothing(t *testing.T) {
	h := build(t, 4)
	result, err := Collect(h, Options{CollectCycles: true})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(result.Freed) != 0 || result.BytesFreed != 0 {
		t.Fatalf("result = %+v", result)
	}
	if err := Verify(h); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestCollectCyclesOnAHeapWithNoGarbageDoesNothing(t *testing.T) {
	h := build(t, 8)
	id := alloc(t, h, "a", 10)
	if err := h.AddRoot("stack", id); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	garbage, err := CollectCycles(h)
	if err != nil {
		t.Fatalf("CollectCycles: %v", err)
	}
	if len(garbage) != 0 {
		t.Fatalf("garbage = %v, want nothing", garbage)
	}
}
