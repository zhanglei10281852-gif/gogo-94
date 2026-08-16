package copying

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

// diamond has one object reachable by three different paths plus one dead holder.
func diamond(t *testing.T) (*heap.Heap, map[string]int) {
	t.Helper()
	h := build(t, 16)
	slots := map[string]int{}
	slots["shared"] = alloc(t, h, "shared", 500)
	slots["c"] = alloc(t, h, "c", 10, slots["shared"], heap.Nil)
	slots["b"] = alloc(t, h, "b", 10, slots["shared"], slots["c"])
	slots["a"] = alloc(t, h, "a", 10, slots["shared"], slots["b"])
	slots["garbage"] = alloc(t, h, "garbage", 7, slots["shared"])
	if err := h.AddRoot("stack", slots["a"]); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	return h, slots
}

func TestCollectRefusesNothingAndAnInconsistentHeap(t *testing.T) {
	if _, err := Collect(nil); err == nil {
		t.Error("an evacuation needs a heap")
	}
	h, slots := diamond(t)
	if err := h.Free(slots["shared"]); err != nil {
		t.Fatalf("Free: %v", err)
	}
	if _, err := Collect(h); err == nil {
		t.Fatal("an inconsistent heap must be refused")
	}
}

func TestEvacuationLeavesFromSpaceUntouched(t *testing.T) {
	h, slots := diamond(t)
	before := h.Snapshot()
	result, err := Collect(h)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if after := h.Snapshot(); after != before {
		t.Fatalf("from-space changed: %+v became %+v", before, after)
	}
	if !h.Occupied(slots["garbage"]) {
		t.Error("an evacuation does not free from-space")
	}
	if result.ToSpace == h {
		t.Error("the evacuation must produce a separate space")
	}
}

func TestSharedObjectIsForwardedExactlyOnce(t *testing.T) {
	h, slots := diamond(t)
	result, err := Collect(h)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(result.Order) != 4 {
		t.Fatalf("evacuated %v, want four objects", result.Order)
	}
	if result.SlotsAfter != 4 {
		t.Fatalf("to-space holds %d object(s), want 4", result.SlotsAfter)
	}
	target := result.Forwarded[slots["shared"]]
	to := result.ToSpace
	// Every holder must point at the one copy, not at copies of its own.
	for _, name := range []string{"a", "b", "c"} {
		holder := to.Object(result.Forwarded[slots[name]])
		if holder.Fields[0] != target {
			t.Fatalf("%s points at %d in to-space, want the single copy at %d",
				name, holder.Fields[0], target)
		}
	}
	if got := to.InternalReferences(target); got != 3 {
		t.Fatalf("the copy is referenced %d time(s) in to-space, want 3", got)
	}
	if err := Verify(h, result); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestSurvivorsAreCompactedIntoTheLowestSlots(t *testing.T) {
	h, _ := diamond(t)
	result, err := Collect(h)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if !result.Compacted {
		t.Fatal("a copying collector compacts its survivors")
	}
	ids := result.ToSpace.IDs()
	for index, id := range ids {
		if id != index {
			t.Fatalf("to-space slots = %v, want them consecutive from zero", ids)
		}
	}
}

func TestEvacuationOrderIsBreadthFirstFromTheRoots(t *testing.T) {
	h, slots := diamond(t)
	result, err := Collect(h)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	want := []int{slots["a"], slots["shared"], slots["b"], slots["c"]}
	if len(result.Order) != len(want) {
		t.Fatalf("order = %v, want %v", result.Order, want)
	}
	for index := range want {
		if result.Order[index] != want[index] {
			t.Fatalf("order = %v, want %v", result.Order, want)
		}
	}
}

func TestRootsAreCarriedOverToTheirCopies(t *testing.T) {
	h, slots := diamond(t)
	if err := h.AddRoot("registers", slots["shared"]); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	result, err := Collect(h)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	for _, name := range []string{"stack", "registers"} {
		target, ok := result.ToSpace.Root(name)
		if !ok {
			t.Fatalf("root %q was not carried over", name)
		}
		source, _ := h.Root(name)
		if target != result.Forwarded[source] {
			t.Fatalf("root %q points at %d, want %d", name, target, result.Forwarded[source])
		}
	}
	if err := Verify(h, result); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestUnreachableObjectsAreAbandoned(t *testing.T) {
	h, slots := diamond(t)
	result, err := Collect(h)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(result.Abandoned) != 1 || result.Abandoned[0] != slots["garbage"] {
		t.Fatalf("abandoned = %v, want the unreachable holder", result.Abandoned)
	}
	if result.BytesFreed != 7 {
		t.Fatalf("freed %d byte(s), want 7", result.BytesFreed)
	}
	if _, forwarded := result.Forwarded[slots["garbage"]]; forwarded {
		t.Error("an unreachable object must not be forwarded")
	}
}

func TestACycleIsEvacuatedWithoutLooping(t *testing.T) {
	h := build(t, 8)
	a := alloc(t, h, "a", 10, heap.Nil)
	b := alloc(t, h, "b", 10, a)
	if err := h.Store(a, 0, b); err != nil {
		t.Fatalf("Store: %v", err)
	}
	if err := h.AddRoot("stack", a); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	result, err := Collect(h)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(result.Order) != 2 {
		t.Fatalf("evacuated %v, want both members once", result.Order)
	}
	to := result.ToSpace
	copyA := to.Object(result.Forwarded[a])
	copyB := to.Object(result.Forwarded[b])
	if copyA.Fields[0] != result.Forwarded[b] || copyB.Fields[0] != result.Forwarded[a] {
		t.Fatal("the cycle must be preserved under forwarding")
	}
	if err := Verify(h, result); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestSelfReferenceIsPreserved(t *testing.T) {
	h := build(t, 8)
	self := alloc(t, h, "self", 10, heap.Nil)
	if err := h.Store(self, 0, self); err != nil {
		t.Fatalf("Store: %v", err)
	}
	if err := h.AddRoot("stack", self); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	result, err := Collect(h)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	target := result.Forwarded[self]
	if got := result.ToSpace.Object(target).Fields[0]; got != target {
		t.Fatalf("the copy points at %d, want itself at %d", got, target)
	}
}

func TestNilFieldsStayNil(t *testing.T) {
	h := build(t, 8)
	id := alloc(t, h, "holder", 10, heap.Nil, heap.Nil)
	if err := h.AddRoot("stack", id); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	result, err := Collect(h)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	copied := result.ToSpace.Object(result.Forwarded[id])
	for index, field := range copied.Fields {
		if field != heap.Nil {
			t.Fatalf("field %d came out as %d, want nil", index, field)
		}
	}
}

func TestGenerationAgeAndPinningAreCarriedOver(t *testing.T) {
	h := build(t, 8)
	id := alloc(t, h, "tenured", 10)
	object := h.Object(id)
	object.Generation = heap.Old
	object.Age = 7
	object.Pinned = true
	if err := h.AddRoot("stack", id); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	result, err := Collect(h)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	copied := result.ToSpace.Object(result.Forwarded[id])
	if copied.Generation != heap.Old || copied.Age != 7 || !copied.Pinned {
		t.Fatalf("the copy lost its metadata: %+v", copied)
	}
}

func TestEmptyHeapEvacuatesToNothing(t *testing.T) {
	h := build(t, 4)
	result, err := Collect(h)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(result.Order) != 0 || result.SlotsAfter != 0 {
		t.Fatalf("result = %+v", result)
	}
	if !result.Compacted {
		t.Error("an empty space is compacted")
	}
	if err := Verify(h, result); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestVerifyCatchesADuplicatedForwarding(t *testing.T) {
	h, slots := diamond(t)
	result, err := Collect(h)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	broken := result
	broken.Forwarded = map[int]int{}
	for source, target := range result.Forwarded {
		broken.Forwarded[source] = target
	}
	// Point two sources at the same copy, which is what a lost identity looks like
	// from the other direction.
	broken.Forwarded[slots["garbage"]] = broken.Forwarded[slots["shared"]]
	if err := Verify(h, broken); err == nil {
		t.Error("two sources forwarded to one slot must be caught")
	}
}

func TestSharedObjectsListsTheOnesWithSeveralHolders(t *testing.T) {
	h, slots := diamond(t)
	shared := SharedObjects(h)
	if len(shared) != 1 || shared[0] != slots["shared"] {
		t.Fatalf("SharedObjects = %v, want the shared buffer", shared)
	}
}
