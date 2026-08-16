package finalize

import (
	"testing"

	"Reclaimer/internal/heap"
	"Reclaimer/internal/marksweep"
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

func TestRegisterRefusesBadArguments(t *testing.T) {
	h := build(t, 8)
	queue := NewQueue()
	id := alloc(t, h, "a", 10)
	if err := queue.Register(h, 99, "close", ""); err == nil {
		t.Error("registering for an empty slot must be refused")
	}
	if err := queue.Register(h, id, "", ""); err == nil {
		t.Error("a finalizer needs a name")
	}
	if err := queue.Register(h, id, "close", ""); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if got := queue.Registered(); len(got) != 1 || got[0].State != StateRegistered {
		t.Fatalf("registry = %+v", got)
	}
}

func TestRegisteringTwiceReplacesTheFinalizer(t *testing.T) {
	h := build(t, 8)
	queue := NewQueue()
	id := alloc(t, h, "a", 10)
	if err := queue.Register(h, id, "first", ""); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := queue.Register(h, id, "second", "revived"); err != nil {
		t.Fatalf("Register: %v", err)
	}
	registration, ok := queue.Registration(id)
	if !ok || registration.Name != "second" || registration.Resurrect != "revived" {
		t.Fatalf("registration = %+v", registration)
	}
	if len(queue.Registered()) != 1 {
		t.Fatalf("registry = %+v, want one entry", queue.Registered())
	}
	if _, ok := queue.Registration(99); ok {
		t.Error("an unregistered slot has no registration")
	}
}

func TestDiscoverQueuesUnreachableRegisteredObjects(t *testing.T) {
	h := build(t, 8)
	queue := NewQueue()
	kept := alloc(t, h, "kept", 10)
	doomed := alloc(t, h, "doomed", 10)
	plain := alloc(t, h, "plain", 10)
	if err := h.AddRoot("stack", kept); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	if err := queue.Register(h, doomed, "close", ""); err != nil {
		t.Fatalf("Register: %v", err)
	}
	discovery := queue.Discover(h)
	if len(discovery.Queued) != 1 || discovery.Queued[0] != doomed {
		t.Fatalf("queued = %v, want the registered object", discovery.Queued)
	}
	if len(discovery.Collectable) != 1 || discovery.Collectable[0] != plain {
		t.Fatalf("collectable = %v, want the unregistered object", discovery.Collectable)
	}
	if pending := queue.Pending(); len(pending) != 1 || pending[0] != doomed {
		t.Fatalf("pending = %v", pending)
	}
	if retained := queue.Retained(); !retained[doomed] {
		t.Fatalf("retained = %v, want the queued object", retained)
	}
	if err := queue.Verify(h); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestDiscoveringTwiceDoesNotQueueTwice(t *testing.T) {
	h := build(t, 8)
	queue := NewQueue()
	doomed := alloc(t, h, "doomed", 10)
	if err := queue.Register(h, doomed, "close", ""); err != nil {
		t.Fatalf("Register: %v", err)
	}
	queue.Discover(h)
	queue.Discover(h)
	if pending := queue.Pending(); len(pending) != 1 {
		t.Fatalf("pending = %v, want one entry", pending)
	}
	if err := queue.Verify(h); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestRunningAFinalizerWithoutResurrectionLeavesItCollectable(t *testing.T) {
	h := build(t, 8)
	queue := NewQueue()
	doomed := alloc(t, h, "doomed", 10)
	if err := queue.Register(h, doomed, "close", ""); err != nil {
		t.Fatalf("Register: %v", err)
	}
	queue.Discover(h)
	run, err := queue.Run(h)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(run.Ran) != 1 || run.Names[0] != "close" {
		t.Fatalf("run = %+v", run)
	}
	if len(run.Resurrected) != 0 || len(run.NowCollectable) != 1 {
		t.Fatalf("run = %+v", run)
	}
	registration, _ := queue.Registration(doomed)
	if registration.State != StateFinalized {
		t.Fatalf("state = %q, want finalized", registration.State)
	}
	if queue.Runs() != 1 || queue.Resurrections() != 0 {
		t.Errorf("runs = %d, resurrections = %d", queue.Runs(), queue.Resurrections())
	}
	// A second cycle finds it collectable rather than queueing it again.
	discovery := queue.Discover(h)
	if len(discovery.Queued) != 0 || len(discovery.Collectable) != 1 {
		t.Fatalf("discovery = %+v", discovery)
	}
	if _, err := marksweep.Collect(h, marksweep.Options{}); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if h.Occupied(doomed) {
		t.Fatal("a finalized object must be collectable")
	}
}

func TestAResurrectingFinalizerMakesItsObjectReachableAgain(t *testing.T) {
	h := build(t, 8)
	queue := NewQueue()
	handle := alloc(t, h, "handle", 10)
	if err := queue.Register(h, handle, "close-handle", "zombie"); err != nil {
		t.Fatalf("Register: %v", err)
	}
	queue.Discover(h)
	run, err := queue.Run(h)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(run.Resurrected) != 1 || run.Resurrected[0] != handle {
		t.Fatalf("resurrected = %v", run.Resurrected)
	}
	if _, ok := h.Root("zombie"); !ok {
		t.Fatal("the resurrection root must be bound")
	}
	if _, err := marksweep.Collect(h, marksweep.Options{}); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if !h.Occupied(handle) {
		t.Fatal("a resurrected object survives the collection that found it")
	}
	if queue.Resurrections() != 1 {
		t.Errorf("resurrections = %d, want 1", queue.Resurrections())
	}
	// Dropping the resurrection root makes it garbage, and it is not finalized twice.
	if err := h.DropRoot("zombie"); err != nil {
		t.Fatalf("DropRoot: %v", err)
	}
	discovery := queue.Discover(h)
	if len(discovery.Queued) != 0 {
		t.Fatalf("queued = %v; an object is finalized at most once", discovery.Queued)
	}
	if _, err := marksweep.Collect(h, marksweep.Options{}); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if h.Occupied(handle) {
		t.Fatal("the second death is final")
	}
}

func TestRegisteringAFinalizedObjectIsRefused(t *testing.T) {
	h := build(t, 8)
	queue := NewQueue()
	id := alloc(t, h, "a", 10)
	if err := queue.Register(h, id, "close", "revived"); err != nil {
		t.Fatalf("Register: %v", err)
	}
	queue.Discover(h)
	if _, err := queue.Run(h); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := queue.Register(h, id, "again", ""); err == nil {
		t.Fatal("a finalized object cannot be registered again")
	}
}

func TestRunningAnEmptyQueueDoesNothing(t *testing.T) {
	h := build(t, 8)
	queue := NewQueue()
	run, err := queue.Run(h)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(run.Ran) != 0 || run.Explanation == "" {
		t.Fatalf("run = %+v", run)
	}
}

func TestRunRefusesToFinalizeAFreedSlot(t *testing.T) {
	h := build(t, 8)
	queue := NewQueue()
	id := alloc(t, h, "a", 10)
	if err := queue.Register(h, id, "close", ""); err != nil {
		t.Fatalf("Register: %v", err)
	}
	queue.Discover(h)
	// Freeing a queued object behind the queue's back is exactly the mistake the
	// retention set exists to prevent.
	if err := h.Free(id); err != nil {
		t.Fatalf("Free: %v", err)
	}
	if _, err := queue.Run(h); err == nil {
		t.Fatal("finalizing a freed slot must be refused")
	}
	if err := queue.Verify(h); err == nil {
		t.Error("Verify must notice a queued slot that holds nothing")
	}
}

func TestForgetCancelsARegistrationAndDequeuesIt(t *testing.T) {
	h := build(t, 8)
	queue := NewQueue()
	id := alloc(t, h, "a", 10)
	if err := queue.Register(h, id, "close", ""); err != nil {
		t.Fatalf("Register: %v", err)
	}
	queue.Discover(h)
	if len(queue.Pending()) != 1 {
		t.Fatalf("pending = %v", queue.Pending())
	}
	if err := queue.Forget(id); err != nil {
		t.Fatalf("Forget: %v", err)
	}
	if len(queue.Pending()) != 0 || len(queue.Registered()) != 0 {
		t.Fatalf("pending = %v, registry = %v", queue.Pending(), queue.Registered())
	}
	if err := queue.Forget(id); err == nil {
		t.Error("forgetting an unregistered slot must be refused")
	}
	if err := queue.Verify(h); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestRegisteredIsOrderedBySlot(t *testing.T) {
	h := build(t, 8)
	queue := NewQueue()
	first := alloc(t, h, "first", 10)
	second := alloc(t, h, "second", 10)
	if err := queue.Register(h, second, "b", ""); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := queue.Register(h, first, "a", ""); err != nil {
		t.Fatalf("Register: %v", err)
	}
	registry := queue.Registered()
	if registry[0].Object != first || registry[1].Object != second {
		t.Fatalf("registry = %+v, want slot order", registry)
	}
}
