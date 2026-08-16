package marksweep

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

func alloc(t *testing.T, h *heap.Heap, label string, bytes int, fields ...int) int {
	t.Helper()
	id, err := h.Allocate(label, "node", bytes, fields)
	if err != nil {
		t.Fatalf("Allocate(%s): %v", label, err)
	}
	return id
}

// tree is a rooted tree with a shared leaf plus a detached pair.
func tree(t *testing.T) (*heap.Heap, map[string]int) {
	t.Helper()
	h := build(t, 16)
	slots := map[string]int{}
	slots["leaf"] = alloc(t, h, "leaf", 100)
	slots["left"] = alloc(t, h, "left", 10, slots["leaf"], heap.Nil)
	slots["right"] = alloc(t, h, "right", 10, slots["leaf"], heap.Nil)
	slots["root"] = alloc(t, h, "root", 10, slots["left"], slots["right"])
	slots["dropped"] = alloc(t, h, "dropped", 50)
	slots["orphan"] = alloc(t, h, "orphan", 20, slots["dropped"])
	if err := h.AddRoot("stack", slots["root"]); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	return h, slots
}

func TestCollectRefusesNothingAndAnInconsistentHeap(t *testing.T) {
	if _, err := Collect(nil, Options{}); err == nil {
		t.Error("a collection needs a heap")
	}
	h, slots := tree(t)
	// Free a slot behind its holder's back so the heap no longer validates.
	if err := h.Free(slots["leaf"]); err != nil {
		t.Fatalf("Free: %v", err)
	}
	if _, err := Collect(h, Options{}); err == nil {
		t.Fatal("an inconsistent heap must be refused")
	}
}

func TestMarkFindsExactlyTheReachableObjects(t *testing.T) {
	h, slots := tree(t)
	marks := Mark(h)
	for _, name := range []string{"root", "left", "right", "leaf"} {
		if !marks[slots[name]] {
			t.Errorf("%s is reachable and must be marked", name)
		}
	}
	for _, name := range []string{"orphan", "dropped"} {
		if marks[slots[name]] {
			t.Errorf("%s is unreachable and must not be marked", name)
		}
	}
	if len(marks) != 4 {
		t.Fatalf("marked %d object(s), want 4", len(marks))
	}
	// Marking changes nothing.
	if h.Live() != 6 {
		t.Fatalf("Mark freed something: %d object(s) remain", h.Live())
	}
}

func TestSweepFreesEverythingUnmarked(t *testing.T) {
	h, slots := tree(t)
	result, err := Collect(h, Options{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(result.Marked) != 4 || len(result.Swept) != 2 {
		t.Fatalf("marked %v, swept %v", result.Marked, result.Swept)
	}
	if result.SlotsBefore != 6 || result.SlotsAfter != 4 {
		t.Fatalf("live objects %d -> %d, want 6 -> 4", result.SlotsBefore, result.SlotsAfter)
	}
	if result.BytesFreed != 70 {
		t.Fatalf("freed %d byte(s), want 70", result.BytesFreed)
	}
	if h.Occupied(slots["orphan"]) || h.Occupied(slots["dropped"]) {
		t.Fatal("the unreachable pair must be gone")
	}
	if !h.Occupied(slots["leaf"]) {
		t.Fatal("the shared leaf must survive")
	}
	if err := Verify(h, result); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if result.Explanation == "" {
		t.Error("a result must explain itself")
	}
}

func TestCollectingTwiceChangesNothingTheSecondTime(t *testing.T) {
	h, _ := tree(t)
	if _, err := Collect(h, Options{}); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	second, err := Collect(h, Options{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(second.Swept) != 0 || second.BytesFreed != 0 {
		t.Fatalf("the second collection swept %v", second.Swept)
	}
}

func TestMarkBitsDoNotSurviveACycle(t *testing.T) {
	h, slots := tree(t)
	if _, err := Collect(h, Options{}); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	// The leaf is now reachable only through left and right. Dropping the root makes
	// the whole tree garbage, and a collector that kept its old marks would keep the
	// tree alive.
	if err := h.DropRoot("stack"); err != nil {
		t.Fatalf("DropRoot: %v", err)
	}
	result, err := Collect(h, Options{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(result.Marked) != 0 {
		t.Fatalf("marked %v, want nothing", result.Marked)
	}
	if h.Live() != 0 {
		t.Fatalf("%d object(s) survived a heap with no roots", h.Live())
	}
	for _, name := range []string{"root", "left", "right", "leaf"} {
		if h.Occupied(slots[name]) {
			t.Errorf("%s survived without a root", name)
		}
	}
}

func TestACycleWithNoRootIsCollected(t *testing.T) {
	h := build(t, 8)
	a := alloc(t, h, "a", 10, heap.Nil)
	b := alloc(t, h, "b", 10, a)
	if err := h.Store(a, 0, b); err != nil {
		t.Fatalf("Store: %v", err)
	}
	kept := alloc(t, h, "kept", 10)
	if err := h.AddRoot("stack", kept); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	result, err := Collect(h, Options{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(result.Swept) != 2 {
		t.Fatalf("swept %v, want the whole cycle", result.Swept)
	}
	if h.Occupied(a) || h.Occupied(b) {
		t.Fatal("a tracing collector reclaims an unrooted cycle")
	}
}

func TestACycleReachableFromARootSurvives(t *testing.T) {
	h := build(t, 8)
	a := alloc(t, h, "a", 10, heap.Nil)
	b := alloc(t, h, "b", 10, a)
	if err := h.Store(a, 0, b); err != nil {
		t.Fatalf("Store: %v", err)
	}
	if err := h.AddRoot("stack", a); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	if _, err := Collect(h, Options{}); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if !h.Occupied(a) || !h.Occupied(b) {
		t.Fatal("a rooted cycle must survive intact")
	}
}

func TestPinnedObjectsSurviveWithoutARoot(t *testing.T) {
	h := build(t, 8)
	pinned := alloc(t, h, "pinned", 10)
	h.Object(pinned).Pinned = true
	loose := alloc(t, h, "loose", 10)
	result, err := Collect(h, Options{Trace: true})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if !h.Occupied(pinned) {
		t.Fatal("a pinned object must survive even unreachable")
	}
	if h.Occupied(loose) {
		t.Fatal("an unpinned unreachable object must be swept")
	}
	found := false
	for _, event := range result.Events {
		if event.Object == pinned && strings.Contains(event.Detail, "pinned") {
			found = true
		}
	}
	if !found {
		t.Errorf("the trace must explain why the pinned object was kept: %+v", result.Events)
	}
	if err := Verify(h, result); err != nil {
		t.Fatalf("Verify must tolerate a pinned survivor: %v", err)
	}
}

func TestTraceRecordsBothPhases(t *testing.T) {
	h, _ := tree(t)
	result, err := Collect(h, Options{Trace: true})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	marks, sweeps := 0, 0
	for _, event := range result.Events {
		switch event.Phase {
		case PhaseMark:
			marks++
		case PhaseSweep:
			sweeps++
		}
		if event.Detail == "" {
			t.Errorf("event %+v carries no detail", event)
		}
	}
	if marks != 4 || sweeps != 2 {
		t.Fatalf("trace recorded %d mark(s) and %d sweep(s), want 4 and 2", marks, sweeps)
	}
	quiet, err := Collect(h, Options{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(quiet.Events) != 0 {
		t.Errorf("a run without tracing records nothing, got %+v", quiet.Events)
	}
}

func TestTraceNamesHowAnObjectWasReached(t *testing.T) {
	h, slots := tree(t)
	result, err := Collect(h, Options{Trace: true})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	for _, event := range result.Events {
		if event.Phase != PhaseMark {
			continue
		}
		if event.Object == slots["root"] && !strings.Contains(event.Detail, "root(s)") {
			t.Errorf("the rooted object must name its root: %q", event.Detail)
		}
		if event.Object == slots["leaf"] && !strings.Contains(event.Detail, "path of length") {
			t.Errorf("a nested object must name its path: %q", event.Detail)
		}
	}
}

func TestVerifyCatchesABrokenCollection(t *testing.T) {
	h, slots := tree(t)
	result, err := Collect(h, Options{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	// Claim an object was swept that is still there.
	broken := result
	broken.Swept = append(append([]int(nil), result.Swept...), slots["leaf"])
	if err := Verify(h, broken); err == nil {
		t.Error("a slot reported as swept but still occupied must be caught")
	}
	// Claim an object was marked that has been freed.
	broken = result
	broken.Marked = append(append([]int(nil), result.Marked...), slots["orphan"])
	if err := Verify(h, broken); err == nil {
		t.Error("a slot reported as marked but freed must be caught")
	}
}

func TestEmptyHeapCollectsToNothing(t *testing.T) {
	h := build(t, 4)
	result, err := Collect(h, Options{Trace: true})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(result.Marked) != 0 || len(result.Swept) != 0 || result.BytesFreed != 0 {
		t.Fatalf("result = %+v", result)
	}
	if err := Verify(h, result); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}
