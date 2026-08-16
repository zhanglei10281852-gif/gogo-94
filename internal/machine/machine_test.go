package machine

import (
	"strings"
	"testing"

	"Reclaimer/internal/heap"
	"Reclaimer/internal/scenario"
)

// document is a two object graph with one root, used as the starting point for the
// programs below.
func document() scenario.Document {
	return scenario.Document{
		SchemaVersion: scenario.SchemaVersion,
		Capacity:      16,
		PromotionAge:  2,
		Objects: []scenario.ObjectSpec{
			{Name: "globals", Kind: "node", Bytes: 10, Fields: []string{"nil", "nil"}},
			{Name: "leaf", Kind: "buffer", Bytes: 40},
		},
		Roots: map[string]string{"stack": "globals"},
	}
}

func start(t *testing.T, document scenario.Document) *Machine {
	t.Helper()
	h, names, err := document.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	engine, err := New(h, names, document.Promotion())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return engine
}

func run(t *testing.T, document scenario.Document, program []scenario.Step) (*Machine, Result) {
	t.Helper()
	engine := start(t, document)
	result, err := engine.Run(program)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return engine, result
}

func TestNewSeedsTheRememberedSetFromTheInitialHeap(t *testing.T) {
	spec := document()
	spec.Objects[0].Generation = "old"
	spec.Objects[0].Fields = []string{"leaf", "nil"}
	engine := start(t, spec)
	remembered := engine.Collector().Remembered()
	if len(remembered) != 1 {
		t.Fatalf("remembered = %v, want the old holder from the document", remembered)
	}
	if missing := engine.Collector().MissingBarriers(); len(missing) != 0 {
		t.Fatalf("missing barriers = %v, want none", missing)
	}
}

func TestNewRefusesNothing(t *testing.T) {
	if _, err := New(nil, nil, 2); err == nil {
		t.Error("a machine needs a heap")
	}
	engine := start(t, document())
	if engine.Heap() == nil || engine.Collector() == nil || engine.Queue() == nil {
		t.Fatal("a machine exposes its heap, collector and finalizer queue")
	}
}

func TestAllocateRecordsTheNewSlot(t *testing.T) {
	engine, result := run(t, document(), []scenario.Step{
		{Op: scenario.OpAllocate, Name: "fresh", Kind: "buffer", Bytes: 64},
	})
	if len(result.Records) != 1 {
		t.Fatalf("records = %+v", result.Records)
	}
	record := result.Records[0]
	if !strings.Contains(record.Detail, "allocated \"fresh\"") {
		t.Errorf("detail = %q", record.Detail)
	}
	if record.Live != 3 || record.Bytes != 114 {
		t.Fatalf("census = %d object(s), %d byte(s)", record.Live, record.Bytes)
	}
	if _, err := engine.Slot("fresh"); err != nil {
		t.Fatalf("the new name must resolve: %v", err)
	}
	if result.Names["fresh"] == 0 && result.Names["globals"] == 0 {
		t.Error("the slot table must carry the new name")
	}
}

func TestAllocateCanReferenceExistingObjects(t *testing.T) {
	engine, _ := run(t, document(), []scenario.Step{
		{Op: scenario.OpAllocate, Name: "holder", Bytes: 8, Fields: []string{"leaf", "nil"}},
	})
	holder, err := engine.Slot("holder")
	if err != nil {
		t.Fatalf("Slot: %v", err)
	}
	leaf, err := engine.Slot("leaf")
	if err != nil {
		t.Fatalf("Slot: %v", err)
	}
	if got, _ := engine.Heap().Load(holder, 0); got != leaf {
		t.Fatalf("field 0 = %d, want the leaf at %d", got, leaf)
	}
	if got, _ := engine.Heap().Load(holder, 1); got != heap.Nil {
		t.Fatalf("field 1 = %d, want nil", got)
	}
}

func TestStoreAndClearAreRecorded(t *testing.T) {
	engine, result := run(t, document(), []scenario.Step{
		{Op: scenario.OpStore, Object: "globals", Field: 0, Target: "leaf"},
		{Op: scenario.OpClear, Object: "globals", Field: 0},
	})
	if !strings.Contains(result.Records[0].Detail, "stored \"leaf\"") {
		t.Errorf("store detail = %q", result.Records[0].Detail)
	}
	if !strings.Contains(result.Records[1].Detail, "cleared") {
		t.Errorf("clear detail = %q", result.Records[1].Detail)
	}
	globals, _ := engine.Slot("globals")
	if got, _ := engine.Heap().Load(globals, 0); got != heap.Nil {
		t.Fatalf("field 0 = %d, want nil after the clear", got)
	}
}

func TestStoreNilIsSpelledOut(t *testing.T) {
	_, result := run(t, document(), []scenario.Step{
		{Op: scenario.OpStore, Object: "globals", Field: 0, Target: "nil"},
	})
	if !strings.Contains(result.Records[0].Detail, "stored nil") {
		t.Errorf("detail = %q", result.Records[0].Detail)
	}
}

func TestRootAndUnrootAreRecorded(t *testing.T) {
	engine, result := run(t, document(), []scenario.Step{
		{Op: scenario.OpRoot, Root: "extra", Object: "leaf"},
		{Op: scenario.OpUnroot, Root: "extra"},
	})
	if !strings.Contains(result.Records[0].Detail, "bound root") {
		t.Errorf("root detail = %q", result.Records[0].Detail)
	}
	if !strings.Contains(result.Records[1].Detail, "dropped root") {
		t.Errorf("unroot detail = %q", result.Records[1].Detail)
	}
	if _, ok := engine.Heap().Root("extra"); ok {
		t.Error("the root must be gone")
	}
}

func TestPromoteMovesAnObjectToTheOldGeneration(t *testing.T) {
	engine, result := run(t, document(), []scenario.Step{
		{Op: scenario.OpPromote, Object: "globals"},
	})
	globals, _ := engine.Slot("globals")
	if !engine.Collector().IsOld(globals) {
		t.Fatal("the object must be old")
	}
	if result.Records[0].Old != 1 || result.Records[0].Young != 1 {
		t.Fatalf("census = %d young, %d old", result.Records[0].Young, result.Records[0].Old)
	}
}

func TestMinorCollectionFreesTheUnrootedYoungObject(t *testing.T) {
	engine, result := run(t, document(), []scenario.Step{
		{Op: scenario.OpMinor},
	})
	leaf := result.Records[0].Freed
	if len(leaf) != 1 {
		t.Fatalf("freed = %v, want the unrooted leaf", leaf)
	}
	if _, err := engine.Slot("leaf"); err == nil {
		t.Fatal("the freed name must no longer resolve")
	}
	if result.MinorRuns != 1 {
		t.Errorf("minor runs = %d, want 1", result.MinorRuns)
	}
	if names := engine.LiveNames(); len(names) != 1 || names[0] != "globals" {
		t.Fatalf("live names = %v", names)
	}
}

func TestMajorCollectionIsRecorded(t *testing.T) {
	_, result := run(t, document(), []scenario.Step{
		{Op: scenario.OpMajor},
	})
	if result.MajorRuns != 1 {
		t.Errorf("major runs = %d, want 1", result.MajorRuns)
	}
	if len(result.Records[0].Freed) != 1 {
		t.Fatalf("freed = %v, want the unreachable leaf", result.Records[0].Freed)
	}
	if !strings.Contains(result.Records[0].Detail, "major collection") {
		t.Errorf("detail = %q", result.Records[0].Detail)
	}
}

func TestCollectRunsFinalizerDiscoveryFirst(t *testing.T) {
	_, result := run(t, document(), []scenario.Step{
		{Op: scenario.OpFinalizer, Object: "leaf", Name: "close"},
		{Op: scenario.OpCollect},
	})
	detail := result.Records[1].Detail
	if !strings.Contains(detail, "queued for finalization") {
		t.Errorf("detail = %q", detail)
	}
	if len(result.Finalizers) != 1 || result.Finalizers[0].Name != "close" {
		t.Fatalf("finalizers = %+v", result.Finalizers)
	}
}

func TestPromotionHappensAfterEnoughMinorCollections(t *testing.T) {
	spec := document()
	spec.Roots = map[string]string{"stack": "globals", "held": "leaf"}
	engine, result := run(t, spec, []scenario.Step{
		{Op: scenario.OpMinor},
		{Op: scenario.OpMinor},
	})
	if len(result.Records[0].Promoted) != 0 {
		t.Fatalf("promoted %v after one collection", result.Records[0].Promoted)
	}
	if len(result.Records[1].Promoted) != 2 {
		t.Fatalf("promoted %v after two collections, want both survivors", result.Records[1].Promoted)
	}
	if result.Records[1].Old != 2 || result.Records[1].Young != 0 {
		t.Fatalf("census = %d young, %d old", result.Records[1].Young, result.Records[1].Old)
	}
	if engine.Heap().Live() != 2 {
		t.Fatalf("%d object(s) live, want both", engine.Heap().Live())
	}
}

func TestSlotRefusesUnknownAndFreedNames(t *testing.T) {
	engine, _ := run(t, document(), []scenario.Step{{Op: scenario.OpMinor}})
	if _, err := engine.Slot("ghost"); err == nil {
		t.Error("an unknown name must be refused")
	}
	_, err := engine.Slot("leaf")
	if err == nil {
		t.Fatal("a freed name must be refused")
	}
	if !strings.Contains(err.Error(), "freed") {
		t.Errorf("error = %v", err)
	}
}

func TestRunReportsTheFailingStep(t *testing.T) {
	cases := map[string][]scenario.Step{
		"store into an unknown object": {{Op: scenario.OpStore, Object: "ghost", Target: "leaf"}},
		"store an unknown target":      {{Op: scenario.OpStore, Object: "globals", Target: "ghost"}},
		"store a field that is absent": {{Op: scenario.OpStore, Object: "globals", Field: 9, Target: "leaf"}},
		"clear an unknown object":      {{Op: scenario.OpClear, Object: "ghost"}},
		"root an unknown object":       {{Op: scenario.OpRoot, Root: "extra", Object: "ghost"}},
		"drop a root that is absent":   {{Op: scenario.OpUnroot, Root: "absent"}},
		"promote an unknown object":    {{Op: scenario.OpPromote, Object: "ghost"}},
		"finalize an unknown object":   {{Op: scenario.OpFinalizer, Object: "ghost", Name: "close"}},
		"allocate with a bad field":    {{Op: scenario.OpAllocate, Name: "fresh", Fields: []string{"ghost"}}},
		"allocate without a label":     {{Op: scenario.OpAllocate, Name: "", Bytes: 1}},
		"an unsupported operation":     {{Op: scenario.Operation("compact")}},
	}
	for name, program := range cases {
		engine := start(t, document())
		_, err := engine.Run(program)
		if err == nil {
			t.Errorf("%s must fail", name)
			continue
		}
		if !strings.Contains(err.Error(), "program[0]") {
			t.Errorf("%s: the error must name the step, got %v", name, err)
		}
	}
}

func TestRecordsCarryTheNoteFromTheDocument(t *testing.T) {
	_, result := run(t, document(), []scenario.Step{
		{Op: scenario.OpMinor, Note: "the leaf was never rooted"},
	})
	if result.Records[0].Note != "the leaf was never rooted" {
		t.Errorf("note = %q", result.Records[0].Note)
	}
}

func TestResultSummarisesTheWholeRun(t *testing.T) {
	_, result := run(t, document(), []scenario.Step{
		{Op: scenario.OpAllocate, Name: "fresh", Bytes: 8},
		{Op: scenario.OpMinor},
		{Op: scenario.OpMajor},
	})
	if len(result.Records) != 3 {
		t.Fatalf("records = %d, want 3", len(result.Records))
	}
	if result.MinorRuns != 1 || result.MajorRuns != 1 {
		t.Fatalf("runs = %d minor, %d major", result.MinorRuns, result.MajorRuns)
	}
	if result.Snapshot.Live != 1 {
		t.Fatalf("snapshot = %+v", result.Snapshot)
	}
	if result.Explanation == "" {
		t.Error("a run must explain itself")
	}
	if len(result.MissedBarrier) != 0 {
		t.Fatalf("missing barriers = %v, want none", result.MissedBarrier)
	}
}

func TestRunningNoStepsIsHarmless(t *testing.T) {
	_, result := run(t, document(), nil)
	if len(result.Records) != 0 {
		t.Fatalf("records = %+v", result.Records)
	}
	if result.Snapshot.Live != 2 {
		t.Fatalf("snapshot = %+v", result.Snapshot)
	}
}
