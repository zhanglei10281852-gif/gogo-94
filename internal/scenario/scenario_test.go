package scenario

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"Reclaimer/internal/heap"
)

func sound() Document {
	return Document{
		SchemaVersion: SchemaVersion,
		Label:         "a small graph",
		Capacity:      8,
		Objects: []ObjectSpec{
			{Name: "root", Kind: "node", Bytes: 10, Fields: []string{"leaf", "nil"}},
			{Name: "leaf", Kind: "buffer", Bytes: 20},
		},
		Roots: map[string]string{"stack": "root"},
	}
}

func write(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "scenario.json")
	if err := os.WriteFile(path, []byte(body), 0o640); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

func TestOperationsAreSortedAndComplete(t *testing.T) {
	operations := Operations()
	if len(operations) != 10 {
		t.Fatalf("Operations returned %d entries, want 10", len(operations))
	}
	for index := 1; index < len(operations); index++ {
		if operations[index-1] >= operations[index] {
			t.Fatalf("Operations is not sorted at %d: %q then %q",
				index, operations[index-1], operations[index])
		}
	}
}

func TestSoundDocumentValidatesAndBuilds(t *testing.T) {
	document := sound()
	if err := document.Validate(); err != nil {
		t.Fatalf("a sound document must validate: %v", err)
	}
	h, names, err := document.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if h.Capacity() != 8 || h.Live() != 2 {
		t.Fatalf("heap = %d slots, %d live", h.Capacity(), h.Live())
	}
	root, leaf := names["root"], names["leaf"]
	if got, _ := h.Load(root, 0); got != leaf {
		t.Fatalf("root field 0 = %d, want the leaf at %d", got, leaf)
	}
	if got, _ := h.Load(root, 1); got != heap.Nil {
		t.Fatalf("root field 1 = %d, want nil", got)
	}
	if id, ok := h.Root("stack"); !ok || id != root {
		t.Fatalf("root binding = %d, %t", id, ok)
	}
	if document.Name() != "a small graph" {
		t.Errorf("Name = %q", document.Name())
	}
	if (Document{}).Name() != "scenario" {
		t.Error("a document without a label falls back to a generic name")
	}
}

func TestValidateRejectsAForeignSchemaAndBadCapacity(t *testing.T) {
	document := sound()
	document.SchemaVersion = "reclaimer/v0"
	if err := document.Validate(); err == nil {
		t.Error("a foreign schema version must be refused")
	}
	document = sound()
	document.Capacity = 0
	if err := document.Validate(); err == nil {
		t.Error("a non-positive capacity must be refused")
	}
	document = sound()
	document.Capacity = 1
	if err := document.Validate(); err == nil {
		t.Error("objects that do not fit must be refused")
	}
	document = sound()
	document.PromotionAge = -1
	if err := document.Validate(); err == nil {
		t.Error("a negative promotion age must be refused")
	}
	document = sound()
	document.Objects = nil
	if err := document.Validate(); err == nil {
		t.Error("a scenario needs at least one object")
	}
}

func TestValidateChecksObjectsAndReferences(t *testing.T) {
	cases := map[string]func(Document) Document{
		"missing name": func(d Document) Document {
			d.Objects[0].Name = "  "
			return d
		},
		"duplicate name": func(d Document) Document {
			d.Objects[1].Name = "root"
			return d
		},
		"negative size": func(d Document) Document {
			d.Objects[0].Bytes = -1
			return d
		},
		"negative age": func(d Document) Document {
			d.Objects[0].Age = -1
			return d
		},
		"unknown generation": func(d Document) Document {
			d.Objects[0].Generation = "middle"
			return d
		},
		"unknown field target": func(d Document) Document {
			d.Objects[0].Fields = []string{"ghost"}
			return d
		},
		"unknown root target": func(d Document) Document {
			d.Roots = map[string]string{"stack": "ghost"}
			return d
		},
	}
	for name, mutate := range cases {
		if err := mutate(sound()).Validate(); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
}

func TestBuildAcceptsACycleWhateverTheObjectOrder(t *testing.T) {
	document := Document{
		SchemaVersion: SchemaVersion,
		Capacity:      8,
		Objects: []ObjectSpec{
			{Name: "a", Bytes: 10, Fields: []string{"b"}},
			{Name: "b", Bytes: 10, Fields: []string{"a"}},
		},
		Roots: map[string]string{"stack": "a"},
	}
	h, names, err := document.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if got, _ := h.Load(names["a"], 0); got != names["b"] {
		t.Fatalf("a points at %d, want b at %d", got, names["b"])
	}
	if got, _ := h.Load(names["b"], 0); got != names["a"] {
		t.Fatalf("b points at %d, want a at %d", got, names["a"])
	}
	if len(h.Cycles()) != 1 {
		t.Fatalf("cycles = %v, want one", h.Cycles())
	}
}

func TestBuildCarriesGenerationAgeAndPinning(t *testing.T) {
	document := sound()
	document.Objects[0].Generation = "old"
	document.Objects[0].Age = 4
	document.Objects[1].Pinned = true
	h, names, err := document.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	root := h.Object(names["root"])
	if root.Generation != heap.Old || root.Age != 4 {
		t.Fatalf("root = %+v", root)
	}
	if !h.Object(names["leaf"]).Pinned {
		t.Error("the pinned flag must be carried over")
	}
	if h.Object(names["leaf"]).Kind != "buffer" {
		t.Errorf("kind = %q", h.Object(names["leaf"]).Kind)
	}
}

func TestBuildDefaultsTheKind(t *testing.T) {
	document := Document{
		SchemaVersion: SchemaVersion,
		Capacity:      4,
		Objects:       []ObjectSpec{{Name: "a", Bytes: 1}},
	}
	h, names, err := document.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if got := h.Object(names["a"]).Kind; got != "object" {
		t.Fatalf("kind = %q, want the default", got)
	}
}

func TestProgramStepsAreValidatedInOrder(t *testing.T) {
	document := sound()
	document.Program = []Step{
		{Op: OpAllocate, Name: "fresh", Bytes: 8},
		{Op: OpStore, Object: "root", Field: 1, Target: "fresh"},
		{Op: OpRoot, Root: "extra", Object: "fresh"},
		{Op: OpUnroot, Root: "extra"},
		{Op: OpPromote, Object: "root"},
		{Op: OpFinalizer, Object: "leaf", Name: "close"},
		{Op: OpClear, Object: "root", Field: 1},
		{Op: OpMinor},
		{Op: OpMajor},
		{Op: OpCollect},
	}
	if err := document.Validate(); err != nil {
		t.Fatalf("a sound program must validate: %v", err)
	}
}

func TestProgramValidationCatchesEveryMistake(t *testing.T) {
	cases := map[string]Step{
		"unsupported operation":     {Op: "compact"},
		"allocate without a name":   {Op: OpAllocate, Name: "  "},
		"allocate an existing name": {Op: OpAllocate, Name: "root"},
		"allocate a negative size":  {Op: OpAllocate, Name: "fresh", Bytes: -1},
		"allocate an unknown field": {Op: OpAllocate, Name: "fresh", Fields: []string{"ghost"}},
		"store into an unknown":     {Op: OpStore, Object: "ghost", Target: "leaf"},
		"store an unknown":          {Op: OpStore, Object: "root", Target: "ghost"},
		"store a negative field":    {Op: OpStore, Object: "root", Field: -1, Target: "leaf"},
		"clear an unknown":          {Op: OpClear, Object: "ghost"},
		"clear a negative field":    {Op: OpClear, Object: "root", Field: -1},
		"root without a name":       {Op: OpRoot, Root: "", Object: "root"},
		"root an unknown":           {Op: OpRoot, Root: "extra", Object: "ghost"},
		"unroot without a name":     {Op: OpUnroot, Root: ""},
		"promote an unknown":        {Op: OpPromote, Object: "ghost"},
		"finalize an unknown":       {Op: OpFinalizer, Object: "ghost", Name: "close"},
		"finalize without a name":   {Op: OpFinalizer, Object: "leaf", Name: ""},
	}
	for name, step := range cases {
		document := sound()
		document.Program = []Step{step}
		err := document.Validate()
		if err == nil {
			t.Errorf("%s must be refused", name)
			continue
		}
		if !strings.Contains(err.Error(), "program[0]") {
			t.Errorf("%s: the error must name the step, got %v", name, err)
		}
	}
}

func TestAllocationInAProgramMakesItsNameAvailable(t *testing.T) {
	document := sound()
	document.Program = []Step{
		{Op: OpStore, Object: "root", Field: 1, Target: "later"},
		{Op: OpAllocate, Name: "later", Bytes: 8},
	}
	if err := document.Validate(); err == nil {
		t.Fatal("a name may not be used before it is allocated")
	}
	document.Program = []Step{
		{Op: OpAllocate, Name: "later", Bytes: 8},
		{Op: OpStore, Object: "root", Field: 1, Target: "later"},
	}
	if err := document.Validate(); err != nil {
		t.Fatalf("the same steps in order must validate: %v", err)
	}
}

func TestLoadReadsValidatesAndReportsThePath(t *testing.T) {
	path := write(t, `{"schema_version":"reclaimer/v1","capacity":4,"objects":[{"name":"a","bytes":1}]}`+"\n")
	document, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(document.Objects) != 1 || document.Capacity != 4 {
		t.Fatalf("loaded %+v", document)
	}
	path = write(t, `{"schema_version":"reclaimer/v1","capacity":4,"object":[]}`+"\n")
	if _, err := Load(path); err == nil {
		t.Error("a misspelled member must be refused")
	}
	path = write(t, `{"schema_version":"reclaimer/v1","capacity":0,"objects":[]}`+"\n")
	err = func() error { _, err := Load(path); return err }()
	if err == nil {
		t.Fatal("an invalid document must be refused")
	}
	if !strings.Contains(err.Error(), "scenario.json") {
		t.Errorf("the error must name the file, got %v", err)
	}
	if _, err := Load(filepath.Join(t.TempDir(), "absent.json")); err == nil {
		t.Error("a missing file must be refused")
	}
}

func TestPromotionReportsTheRequestedAge(t *testing.T) {
	document := sound()
	if document.Promotion() != 0 {
		t.Errorf("Promotion = %d, want 0 when unset", document.Promotion())
	}
	document.PromotionAge = 3
	if document.Promotion() != 3 {
		t.Errorf("Promotion = %d, want 3", document.Promotion())
	}
}
