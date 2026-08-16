package generational

import (
	"strings"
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

func collector(t *testing.T, h *heap.Heap, age int) *Collector {
	t.Helper()
	c, err := New(h, age)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func alloc(t *testing.T, h *heap.Heap, label string, bytes int, fields ...int) int {
	t.Helper()
	id, err := h.Allocate(label, "node", bytes, fields)
	if err != nil {
		t.Fatalf("Allocate(%s): %v", label, err)
	}
	return id
}

func TestNewRefusesBadArguments(t *testing.T) {
	if _, err := New(nil, 2); err == nil {
		t.Error("a collector needs a heap")
	}
	h := build(t, 4)
	for _, age := range []int{0, -1} {
		if _, err := New(h, age); err == nil {
			t.Errorf("promotion age %d must be refused", age)
		}
	}
	c := collector(t, h, 3)
	if c.PromotionAge() != 3 || c.Heap() != h {
		t.Fatalf("collector = %+v", c)
	}
	if c.MinorRuns() != 0 || c.MajorRuns() != 0 {
		t.Error("a fresh collector has run nothing")
	}
}

func TestAllocationStartsInTheYoungGeneration(t *testing.T) {
	h := build(t, 8)
	c := collector(t, h, 2)
	id, err := c.Allocate("fresh", "buffer", 32, nil)
	if err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	object := h.Object(id)
	if object.Generation != heap.Young || object.Age != 0 {
		t.Fatalf("a fresh object is %s at age %d, want young at age 0", object.Generation, object.Age)
	}
	if !c.IsYoung(id) || c.IsOld(id) {
		t.Error("the generation predicates disagree with the object")
	}
	if c.IsYoung(99) || c.IsOld(99) {
		t.Error("an empty slot is in no generation")
	}
	if _, err := c.Allocate("", "buffer", 32, nil); err == nil {
		t.Error("a bad allocation must be refused")
	}
}

func TestMinorCollectionFreesUnreachableYoungObjects(t *testing.T) {
	h := build(t, 8)
	c := collector(t, h, 5)
	kept := alloc(t, h, "kept", 10)
	dead := alloc(t, h, "dead", 40)
	if err := h.AddRoot("stack", kept); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	result, err := c.Minor()
	if err != nil {
		t.Fatalf("Minor: %v", err)
	}
	if len(result.Collected) != 1 || result.Collected[0] != dead {
		t.Fatalf("collected %v, want the unrooted object", result.Collected)
	}
	if len(result.Survived) != 1 || result.Survived[0] != kept {
		t.Fatalf("survived %v, want the rooted object", result.Survived)
	}
	if result.BytesFreed != 40 {
		t.Fatalf("freed %d byte(s), want 40", result.BytesFreed)
	}
	if result.Kind != "minor" || result.Explanation == "" {
		t.Errorf("result = %+v", result)
	}
	if c.MinorRuns() != 1 {
		t.Errorf("minor runs = %d, want 1", c.MinorRuns())
	}
	if err := c.Verify(result); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestMinorCollectionNeverTouchesTheOldGeneration(t *testing.T) {
	h := build(t, 8)
	c := collector(t, h, 5)
	tenured := alloc(t, h, "tenured", 100)
	h.Object(tenured).Generation = heap.Old
	result, err := c.Minor()
	if err != nil {
		t.Fatalf("Minor: %v", err)
	}
	if len(result.Collected) != 0 {
		t.Fatalf("collected %v; a minor pass must leave the old generation alone", result.Collected)
	}
	if !h.Occupied(tenured) {
		t.Fatal("the unreachable old object must survive a minor collection")
	}
	if result.OldAfter != 1 || result.YoungAfter != 0 {
		t.Fatalf("census = %d young, %d old", result.YoungAfter, result.OldAfter)
	}
}

func TestSurvivorsAgeAndArePromoted(t *testing.T) {
	h := build(t, 8)
	c := collector(t, h, 2)
	kept := alloc(t, h, "kept", 10)
	if err := h.AddRoot("stack", kept); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	first, err := c.Minor()
	if err != nil {
		t.Fatalf("Minor: %v", err)
	}
	if len(first.Promoted) != 0 {
		t.Fatalf("promoted %v after one survival, want none", first.Promoted)
	}
	if h.Object(kept).Age != 1 {
		t.Fatalf("age = %d after one collection, want 1", h.Object(kept).Age)
	}
	second, err := c.Minor()
	if err != nil {
		t.Fatalf("Minor: %v", err)
	}
	if len(second.Promoted) != 1 || second.Promoted[0] != kept {
		t.Fatalf("promoted %v, want the survivor", second.Promoted)
	}
	if !c.IsOld(kept) {
		t.Fatal("a survivor that reached the promotion age must be old")
	}
	third, err := c.Minor()
	if err != nil {
		t.Fatalf("Minor: %v", err)
	}
	if len(third.Promoted) != 0 {
		t.Fatalf("promoted %v; an old object is not promoted again", third.Promoted)
	}
}

func TestPromoteIsIdempotentAndRefusesEmptySlots(t *testing.T) {
	h := build(t, 8)
	c := collector(t, h, 2)
	id := alloc(t, h, "a", 10)
	if err := c.Promote(id); err != nil {
		t.Fatalf("Promote: %v", err)
	}
	if err := c.Promote(id); err != nil {
		t.Fatalf("promoting twice must be harmless: %v", err)
	}
	if !c.IsOld(id) {
		t.Fatal("the object must be old")
	}
	if err := c.Promote(99); err == nil {
		t.Error("promoting an empty slot must be refused")
	}
}

func TestPinnedYoungObjectSurvivesAMinorCollection(t *testing.T) {
	h := build(t, 8)
	c := collector(t, h, 5)
	pinned := alloc(t, h, "pinned", 10)
	h.Object(pinned).Pinned = true
	result, err := c.Minor()
	if err != nil {
		t.Fatalf("Minor: %v", err)
	}
	if len(result.Collected) != 0 {
		t.Fatalf("collected %v, want nothing", result.Collected)
	}
	if !h.Occupied(pinned) {
		t.Fatal("a pinned object survives even unreachable")
	}
	if err := c.Verify(result); err != nil {
		t.Fatalf("Verify must tolerate a pinned survivor: %v", err)
	}
}

func TestRebuildRememberedFindsEveryOldToYoungEdge(t *testing.T) {
	h := build(t, 8)
	c := collector(t, h, 5)
	young := alloc(t, h, "young", 10)
	old := alloc(t, h, "old", 10, young, heap.Nil)
	h.Object(old).Generation = heap.Old
	quiet := alloc(t, h, "quiet", 10, heap.Nil)
	h.Object(quiet).Generation = heap.Old
	if remembered := c.Remembered(); len(remembered) != 0 {
		t.Fatalf("a fresh collector remembers %v", remembered)
	}
	c.RebuildRemembered()
	remembered := c.Remembered()
	if len(remembered) != 1 || remembered[0] != old {
		t.Fatalf("remembered = %v, want only the old object holding a young reference", remembered)
	}
	if missing := c.MissingBarriers(); len(missing) != 0 {
		t.Fatalf("missing barriers = %v, want none after a rebuild", missing)
	}
}

func TestMissingBarrierIsReportedWhenAStoreBypassesTheCollector(t *testing.T) {
	h := build(t, 8)
	c := collector(t, h, 5)
	young := alloc(t, h, "young", 10)
	old := alloc(t, h, "old", 10, heap.Nil)
	h.Object(old).Generation = heap.Old
	c.RebuildRemembered()
	// Writing straight into the heap is what an unbarriered store looks like from
	// the collector's point of view.
	if err := h.Store(old, 0, young); err != nil {
		t.Fatalf("Store: %v", err)
	}
	missing := c.MissingBarriers()
	if len(missing) != 1 || missing[0] != old {
		t.Fatalf("missing barriers = %v, want the old object", missing)
	}
	if err := c.Verify(Result{}); err == nil {
		t.Fatal("Verify must report a missing remembered set entry")
	}
	c.RebuildRemembered()
	if missing := c.MissingBarriers(); len(missing) != 0 {
		t.Fatalf("a rebuild must close the gap, still missing %v", missing)
	}
}

func TestAYoungObjectHeldOnlyByAnOldOneSurvivesWhenRemembered(t *testing.T) {
	h := build(t, 8)
	c := collector(t, h, 5)
	young := alloc(t, h, "young", 64)
	old := alloc(t, h, "old", 10, young, heap.Nil)
	h.Object(old).Generation = heap.Old
	if err := h.AddRoot("globals", old); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	c.RebuildRemembered()
	result, err := c.Minor()
	if err != nil {
		t.Fatalf("Minor: %v", err)
	}
	if len(result.Collected) != 0 {
		t.Fatalf("collected %v; the young object is reachable through the old one", result.Collected)
	}
	if !h.Occupied(young) {
		t.Fatal("a young object held by an old one must survive a minor collection")
	}
	if len(result.RememberedSet) != 1 || result.RememberedSet[0] != old {
		t.Fatalf("remembered set = %v, want the old holder", result.RememberedSet)
	}
	if err := c.Verify(result); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestRememberedSetIsPrunedWhenTheEdgeGoesAway(t *testing.T) {
	h := build(t, 8)
	c := collector(t, h, 5)
	young := alloc(t, h, "young", 10)
	old := alloc(t, h, "old", 10, young, heap.Nil)
	h.Object(old).Generation = heap.Old
	if err := h.AddRoot("globals", old); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	c.RebuildRemembered()
	if len(c.Remembered()) != 1 {
		t.Fatalf("remembered = %v, want one entry", c.Remembered())
	}
	// The old object lets the young one go, so there is nothing left to remember.
	if err := c.Store(old, 0, heap.Nil); err != nil {
		t.Fatalf("Store: %v", err)
	}
	result, err := c.Minor()
	if err != nil {
		t.Fatalf("Minor: %v", err)
	}
	if len(result.Collected) != 1 || result.Collected[0] != young {
		t.Fatalf("collected %v, want the released young object", result.Collected)
	}
	if remembered := c.Remembered(); len(remembered) != 0 {
		t.Fatalf("remembered = %v, want it pruned", remembered)
	}
}

func TestMajorCollectionSweepsBothGenerations(t *testing.T) {
	h := build(t, 8)
	c := collector(t, h, 5)
	keptYoung := alloc(t, h, "kept-young", 10)
	deadYoung := alloc(t, h, "dead-young", 20)
	deadOld := alloc(t, h, "dead-old", 30)
	h.Object(deadOld).Generation = heap.Old
	if err := h.AddRoot("stack", keptYoung); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	result, err := c.Major(true)
	if err != nil {
		t.Fatalf("Major: %v", err)
	}
	if len(result.Collected) != 2 {
		t.Fatalf("collected %v, want both dead objects", result.Collected)
	}
	if h.Occupied(deadYoung) || h.Occupied(deadOld) {
		t.Fatal("a major collection reclaims across generations")
	}
	if result.Kind != "major" || result.BytesFreed != 50 {
		t.Fatalf("result = %+v", result)
	}
	if c.MajorRuns() != 1 {
		t.Errorf("major runs = %d, want 1", c.MajorRuns())
	}
	if err := c.Verify(result); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestMajorCollectionRebuildsTheRememberedSet(t *testing.T) {
	h := build(t, 8)
	c := collector(t, h, 5)
	young := alloc(t, h, "young", 10)
	old := alloc(t, h, "old", 10, young, heap.Nil)
	h.Object(old).Generation = heap.Old
	if err := h.AddRoot("globals", old); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	// The collector has not been told about the edge, so a full collection is what
	// discovers it.
	if remembered := c.Remembered(); len(remembered) != 0 {
		t.Fatalf("remembered = %v, want nothing yet", remembered)
	}
	if _, err := c.Major(false); err != nil {
		t.Fatalf("Major: %v", err)
	}
	remembered := c.Remembered()
	if len(remembered) != 1 || remembered[0] != old {
		t.Fatalf("remembered = %v, want the old holder after a full collection", remembered)
	}
	if missing := c.MissingBarriers(); len(missing) != 0 {
		t.Fatalf("missing barriers = %v, want none", missing)
	}
}

func TestCollectedSlotsLeaveTheRememberedSet(t *testing.T) {
	h := build(t, 8)
	c := collector(t, h, 5)
	young := alloc(t, h, "young", 10)
	old := alloc(t, h, "old", 10, young, heap.Nil)
	h.Object(old).Generation = heap.Old
	c.RebuildRemembered()
	if len(c.Remembered()) != 1 {
		t.Fatalf("remembered = %v", c.Remembered())
	}
	// Nothing is rooted, so a full collection takes both objects with it.
	if _, err := c.Major(false); err != nil {
		t.Fatalf("Major: %v", err)
	}
	if h.Live() != 0 {
		t.Fatalf("%d object(s) survived a heap with no roots", h.Live())
	}
	if remembered := c.Remembered(); len(remembered) != 0 {
		t.Fatalf("remembered = %v, want nothing after everything was freed", remembered)
	}
}

func TestMinorCollectionRefusesAnInconsistentHeap(t *testing.T) {
	h := build(t, 8)
	c := collector(t, h, 5)
	target := alloc(t, h, "target", 10)
	alloc(t, h, "holder", 10, target)
	if err := h.Free(target); err != nil {
		t.Fatalf("Free: %v", err)
	}
	if _, err := c.Minor(); err == nil {
		t.Fatal("an inconsistent heap must be refused")
	}
}

func TestVerifyCatchesASlotReportedAsCollected(t *testing.T) {
	h := build(t, 8)
	c := collector(t, h, 5)
	kept := alloc(t, h, "kept", 10)
	if err := h.AddRoot("stack", kept); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	result, err := c.Minor()
	if err != nil {
		t.Fatalf("Minor: %v", err)
	}
	broken := result
	broken.Collected = []int{kept}
	err = c.Verify(broken)
	if err == nil {
		t.Fatal("a slot reported as collected but still occupied must be caught")
	}
	if !strings.Contains(err.Error(), "still occupied") {
		t.Errorf("error = %v", err)
	}
}

func TestStoreRefusesBadArguments(t *testing.T) {
	h := build(t, 8)
	c := collector(t, h, 5)
	id := alloc(t, h, "a", 10, heap.Nil)
	if err := c.Store(id, 5, heap.Nil); err == nil {
		t.Error("storing into a field the object does not have must be refused")
	}
	if err := c.Store(99, 0, heap.Nil); err == nil {
		t.Error("storing into an empty slot must be refused")
	}
	if err := c.Store(id, 0, 42); err == nil {
		t.Error("storing an empty slot must be refused")
	}
}

func TestBarrierIgnoresNilAndYoungHolders(t *testing.T) {
	h := build(t, 8)
	c := collector(t, h, 5)
	young := alloc(t, h, "young", 10)
	holder := alloc(t, h, "holder", 10, heap.Nil)
	// A young holder pointing at a young target is exactly what a minor trace finds
	// on its own, so nothing needs remembering.
	if err := c.Store(holder, 0, young); err != nil {
		t.Fatalf("Store: %v", err)
	}
	if remembered := c.Remembered(); len(remembered) != 0 {
		t.Fatalf("remembered = %v, want nothing for a young to young store", remembered)
	}
	// Storing nil records nothing either.
	if err := c.Store(holder, 0, heap.Nil); err != nil {
		t.Fatalf("Store: %v", err)
	}
	if remembered := c.Remembered(); len(remembered) != 0 {
		t.Fatalf("remembered = %v, want nothing for a nil store", remembered)
	}
	if c.BarrierChecks() != 2 {
		t.Errorf("barrier checks = %d, want one per store", c.BarrierChecks())
	}
}
