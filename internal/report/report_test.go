package report

import (
	"strings"
	"testing"

	"Reclaimer/internal/copying"
	"Reclaimer/internal/finalize"
	"Reclaimer/internal/generational"
	"Reclaimer/internal/heap"
	"Reclaimer/internal/machine"
	"Reclaimer/internal/marksweep"
	"Reclaimer/internal/refcount"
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

// graph is a rooted pair plus one unreachable object and one cycle.
func graph(t *testing.T) *heap.Heap {
	t.Helper()
	h := build(t, 12)
	leaf := alloc(t, h, "leaf", 20)
	root := alloc(t, h, "root", 10, leaf)
	alloc(t, h, "orphan", 30)
	a := alloc(t, h, "a", 5, heap.Nil)
	b := alloc(t, h, "b", 5, a)
	if err := h.Store(a, 0, b); err != nil {
		t.Fatalf("Store: %v", err)
	}
	if err := h.AddRoot("stack", root); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	return h
}

func TestTableAlignsColumnsToTheWidestCell(t *testing.T) {
	table := Table{
		Header: []string{"id", "value"},
		Rows:   [][]string{{"a-very-long-identifier", "1"}, {"b", "22"}},
	}
	lines := strings.Split(strings.TrimRight(table.Render(), "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("rendered %d lines, want a header, a rule and two rows", len(lines))
	}
	if lines[0] != "id                      value" {
		t.Errorf("header = %q", lines[0])
	}
	if lines[1] != "----------------------  -----" {
		t.Errorf("rule = %q", lines[1])
	}
	if lines[3] != "b                       22" {
		t.Errorf("second row = %q", lines[3])
	}
}

func TestTableTrimsTrailingPadding(t *testing.T) {
	table := Table{Header: []string{"a", "b"}, Rows: [][]string{{"x", ""}}}
	for _, line := range strings.Split(strings.TrimRight(table.Render(), "\n"), "\n") {
		if strings.HasSuffix(line, " ") {
			t.Errorf("line %q carries trailing padding", line)
		}
	}
}

func TestStatsListsEveryMeasure(t *testing.T) {
	text := Stats(graph(t).Snapshot())
	for _, want := range []string{
		"capacity", "live objects", "free slots", "live bytes", "roots",
		"reachable", "unreachable", "young", "old", "cycles",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("stats are missing %q:\n%s", want, text)
		}
	}
}

func TestGraphShowsReachabilityCyclesAndUnreachableSlots(t *testing.T) {
	text := Graph(graph(t))
	for _, want := range []string{"slot", "label", "reachable", "stack", "cycles:", "unreachable:"} {
		if !strings.Contains(text, want) {
			t.Errorf("graph is missing %q:\n%s", want, text)
		}
	}
	if !strings.Contains(text, "#3 -> #4 -> #3") {
		t.Errorf("the cycle must be rendered as a closed path:\n%s", text)
	}
}

func TestGraphRendersANilFieldAsNil(t *testing.T) {
	h := build(t, 8)
	id := alloc(t, h, "holder", 10, heap.Nil)
	if err := h.AddRoot("stack", id); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	if text := Graph(h); !strings.Contains(text, "nil") {
		t.Errorf("a nil field must render as nil:\n%s", text)
	}
}

func TestGraphOfACleanHeapHasNoFindings(t *testing.T) {
	h := build(t, 8)
	id := alloc(t, h, "a", 10)
	if err := h.AddRoot("stack", id); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	text := Graph(h)
	if strings.Contains(text, "cycles:") || strings.Contains(text, "unreachable:") {
		t.Errorf("a clean heap has nothing to report:\n%s", text)
	}
}

func TestMarkSweepReportNamesBothPhases(t *testing.T) {
	h := graph(t)
	result, err := marksweep.Collect(h, marksweep.Options{Trace: true})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	text := MarkSweep(result)
	for _, want := range []string{"collector: mark-sweep", "marked:", "swept:", "live bytes:", "phase", "mark", "sweep"} {
		if !strings.Contains(text, want) {
			t.Errorf("report is missing %q:\n%s", want, text)
		}
	}
	quiet, err := marksweep.Collect(h, marksweep.Options{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if strings.Contains(MarkSweep(quiet), "phase") {
		t.Error("a run without tracing has no event table")
	}
}

func TestCopyingReportShowsTheForwardingTable(t *testing.T) {
	h := graph(t)
	result, err := copying.Collect(h)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	text := Copying(h, result)
	for _, want := range []string{"collector: copying", "compacted: true", "from", "to", "shared in from-space", "to-space:"} {
		if !strings.Contains(text, want) {
			t.Errorf("report is missing %q:\n%s", want, text)
		}
	}
}

func TestGenerationalReportShowsTheBarrierAndRememberedSet(t *testing.T) {
	h := build(t, 8)
	young := alloc(t, h, "young", 10)
	old := alloc(t, h, "old", 10, young, heap.Nil)
	h.Object(old).Generation = heap.Old
	if err := h.AddRoot("globals", old); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	collector, err := generational.New(h, 2)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	collector.RebuildRemembered()
	result, err := collector.Minor()
	if err != nil {
		t.Fatalf("Minor: %v", err)
	}
	text := Generational(collector, result)
	for _, want := range []string{
		"collector: generational (minor)", "promotion age: 2", "remembered set:",
		"survived:", "collected:", "promoted:", "write barrier:", "generations after:",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("report is missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "missing barriers:") {
		t.Errorf("a correct run reports no missing barrier:\n%s", text)
	}
}

func TestGenerationalReportNamesAMissingBarrier(t *testing.T) {
	h := build(t, 8)
	young := alloc(t, h, "young", 10)
	old := alloc(t, h, "old", 10, heap.Nil)
	h.Object(old).Generation = heap.Old
	if err := h.AddRoot("globals", old); err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	collector, err := generational.New(h, 2)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// A store straight into the heap leaves the collector unaware of the edge.
	if err := h.Store(old, 0, young); err != nil {
		t.Fatalf("Store: %v", err)
	}
	text := Generational(collector, generational.Result{Kind: "minor"})
	if !strings.Contains(text, "missing barriers:") {
		t.Errorf("the report must name the missing barrier:\n%s", text)
	}
}

func TestRefCountReportShowsTheCounts(t *testing.T) {
	h := graph(t)
	result, err := refcount.Collect(h, refcount.Options{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	text := RefCount(h, result)
	for _, want := range []string{"collector: reference counting", "freed:", "leaked:", "count", "internal", "remaining cycles:"} {
		if !strings.Contains(text, want) {
			t.Errorf("report is missing %q:\n%s", want, text)
		}
	}
}

func TestFinalizerReportShowsTheRegistry(t *testing.T) {
	h := build(t, 8)
	id := alloc(t, h, "handle", 10)
	queue := finalize.NewQueue()
	if err := queue.Register(h, id, "close", "zombie"); err != nil {
		t.Fatalf("Register: %v", err)
	}
	discovery := queue.Discover(h)
	run, err := queue.Run(h)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	text := Finalizers(queue, discovery, run)
	for _, want := range []string{"queued:", "collectable:", "ran:", "resurrected:", "finalizer", "state", "close", "zombie"} {
		if !strings.Contains(text, want) {
			t.Errorf("report is missing %q:\n%s", want, text)
		}
	}
}

func TestRunReportShowsEveryStep(t *testing.T) {
	result := machine.Result{
		Records: []machine.Record{
			{Index: 0, Op: "allocate", Detail: "allocated \"a\"", Live: 1, Bytes: 8, Young: 1},
			{Index: 1, Op: "minor", Detail: "minor collection", Live: 0, Freed: []int{0}},
		},
		Snapshot:    heap.Stats{Capacity: 8},
		Remembered:  []int{},
		Explanation: "ran 2 step(s)",
	}
	text := Run(result)
	for _, want := range []string{"steps: 2", "minor collections:", "write barrier hits:", "remembered set:", "step", "op", "freed", "capacity"} {
		if !strings.Contains(text, want) {
			t.Errorf("report is missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "missing barriers:") {
		t.Errorf("a clean run reports no missing barrier:\n%s", text)
	}
	result.MissedBarrier = []int{3}
	if !strings.Contains(Run(result), "missing barriers: #3") {
		t.Error("a run with a missing barrier must say so")
	}
}

func TestEmptySlotListsRenderAsADash(t *testing.T) {
	if got := renderSlots(nil); got != "-" {
		t.Errorf("renderSlots(nil) = %q, want a dash", got)
	}
	if got := renderSlots([]int{1, 2}); got != "#1, #2" {
		t.Errorf("renderSlots = %q", got)
	}
	if got := renderPath(nil); got != "-" {
		t.Errorf("renderPath(nil) = %q, want a dash", got)
	}
}

func TestReportsAreByteIdenticalBetweenCalls(t *testing.T) {
	h := graph(t)
	if Graph(h) != Graph(h) {
		t.Fatal("two renderings of the same heap must be identical")
	}
	if Stats(h.Snapshot()) != Stats(h.Snapshot()) {
		t.Fatal("two renderings of the same census must be identical")
	}
}
