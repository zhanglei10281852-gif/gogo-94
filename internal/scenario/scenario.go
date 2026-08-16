// Package scenario holds the JSON heap descriptions and the small program of heap
// operations Reclaimer can replay.
//
// Objects are named rather than numbered in the document, and the names are
// resolved to slots when the heap is built. A document that hard-coded slot numbers
// would stop describing the same graph the moment a collector compacted it, and the
// whole point of replaying a program is to watch the same graph through several
// collectors.
package scenario

import (
	"fmt"
	"sort"
	"strings"

	"Reclaimer/internal/heap"
	"Reclaimer/internal/strictjson"
)

// SchemaVersion tags a scenario document.
const SchemaVersion = "reclaimer/v1"

// Operation names one heap action a program can take.
type Operation string

// The operations a program may use.
const (
	OpAllocate  Operation = "allocate"
	OpStore     Operation = "store"
	OpClear     Operation = "clear"
	OpRoot      Operation = "root"
	OpUnroot    Operation = "unroot"
	OpPromote   Operation = "promote"
	OpFinalizer Operation = "finalizer"
	OpMinor     Operation = "minor"
	OpMajor     Operation = "major"
	OpCollect   Operation = "collect"
)

// Operations returns every supported operation in report order.
func Operations() []Operation {
	return []Operation{
		OpAllocate, OpClear, OpCollect, OpFinalizer, OpMajor, OpMinor,
		OpPromote, OpRoot, OpStore, OpUnroot,
	}
}

// ObjectSpec describes one object in the initial heap.
type ObjectSpec struct {
	Name       string   `json:"name"`
	Kind       string   `json:"kind,omitempty"`
	Bytes      int      `json:"bytes"`
	Fields     []string `json:"fields,omitempty"`
	Generation string   `json:"generation,omitempty"`
	Age        int      `json:"age,omitempty"`
	Pinned     bool     `json:"pinned,omitempty"`
}

// Step is one operation of the program.
type Step struct {
	Op        Operation `json:"op"`
	Object    string    `json:"object,omitempty"`
	Field     int       `json:"field,omitempty"`
	Target    string    `json:"target,omitempty"`
	Root      string    `json:"root,omitempty"`
	Name      string    `json:"name,omitempty"`
	Kind      string    `json:"kind,omitempty"`
	Bytes     int       `json:"bytes,omitempty"`
	Fields    []string  `json:"fields,omitempty"`
	Resurrect string    `json:"resurrect_as,omitempty"`
	Note      string    `json:"note,omitempty"`
}

// Document is one scenario.
type Document struct {
	SchemaVersion string            `json:"schema_version"`
	Label         string            `json:"label,omitempty"`
	Capacity      int               `json:"capacity"`
	PromotionAge  int               `json:"promotion_age,omitempty"`
	Objects       []ObjectSpec      `json:"objects"`
	Roots         map[string]string `json:"roots,omitempty"`
	Program       []Step            `json:"program,omitempty"`
}

// Load reads and validates one scenario document.
func Load(path string) (Document, error) {
	var document Document
	if err := strictjson.DecodeFile(path, &document); err != nil {
		return Document{}, err
	}
	if err := document.Validate(); err != nil {
		return Document{}, fmt.Errorf("%s: %w", path, err)
	}
	return document, nil
}

// Validate checks a document without building anything from it.
func (d Document) Validate() error {
	problems := []string{}
	add := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf(format, args...))
	}
	if d.SchemaVersion != SchemaVersion {
		add("schema_version is %q, want %q", d.SchemaVersion, SchemaVersion)
	}
	if d.Capacity <= 0 {
		add("capacity must be positive, got %d", d.Capacity)
	}
	if d.PromotionAge < 0 {
		add("promotion_age cannot be negative, got %d", d.PromotionAge)
	}
	if len(d.Objects) == 0 {
		add("a scenario needs at least one object")
	}
	if len(d.Objects) > d.Capacity && d.Capacity > 0 {
		add("%d object(s) do not fit in %d slot(s)", len(d.Objects), d.Capacity)
	}
	known := map[string]bool{}
	for index, spec := range d.Objects {
		if strings.TrimSpace(spec.Name) == "" {
			add("objects[%d] needs a name", index)
			continue
		}
		if known[spec.Name] {
			add("object name %q is used twice", spec.Name)
		}
		known[spec.Name] = true
		if spec.Bytes < 0 {
			add("object %q cannot have a negative size", spec.Name)
		}
		if spec.Age < 0 {
			add("object %q cannot have a negative age", spec.Name)
		}
		if spec.Generation != "" && spec.Generation != "young" && spec.Generation != "old" {
			add("object %q has generation %q, want young or old", spec.Name, spec.Generation)
		}
	}
	for index, spec := range d.Objects {
		for position, field := range spec.Fields {
			if field == "" || field == "nil" {
				continue
			}
			if !known[field] {
				add("objects[%d] field %d references the unknown object %q", index, position, field)
			}
		}
	}
	for _, name := range sortedKeys(d.Roots) {
		if strings.TrimSpace(name) == "" {
			add("a root needs a name")
			continue
		}
		if !known[d.Roots[name]] {
			add("root %q references the unknown object %q", name, d.Roots[name])
		}
	}
	for index, step := range d.Program {
		problems = append(problems, step.validate(index, known)...)
	}
	if len(problems) == 0 {
		return nil
	}
	sort.Strings(problems)
	return fmt.Errorf("%s", strings.Join(problems, "; "))
}

// validate checks one program step against the names declared so far. Allocation
// adds a name, so the check walks the program in order.
func (s Step) validate(index int, known map[string]bool) []string {
	problems := []string{}
	add := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf("program[%d] "+format, append([]any{index}, args...)...))
	}
	supported := false
	for _, candidate := range Operations() {
		if candidate == s.Op {
			supported = true
		}
	}
	if !supported {
		add("has the unsupported operation %q", s.Op)
		return problems
	}
	switch s.Op {
	case OpAllocate:
		if strings.TrimSpace(s.Name) == "" {
			add("allocates an object without a name")
			return problems
		}
		if known[s.Name] {
			add("allocates %q, which already exists", s.Name)
		}
		if s.Bytes < 0 {
			add("allocates %q with a negative size", s.Name)
		}
		for position, field := range s.Fields {
			if field == "" || field == "nil" {
				continue
			}
			if !known[field] {
				add("allocates %q with field %d referencing the unknown object %q", s.Name, position, field)
			}
		}
		known[s.Name] = true
	case OpStore:
		if !known[s.Object] {
			add("stores into the unknown object %q", s.Object)
		}
		if s.Target != "" && s.Target != "nil" && !known[s.Target] {
			add("stores the unknown object %q", s.Target)
		}
		if s.Field < 0 {
			add("stores into a negative field index")
		}
	case OpClear:
		if !known[s.Object] {
			add("clears a field of the unknown object %q", s.Object)
		}
		if s.Field < 0 {
			add("clears a negative field index")
		}
	case OpRoot:
		if strings.TrimSpace(s.Root) == "" {
			add("binds a root without a name")
		}
		if !known[s.Object] {
			add("binds a root to the unknown object %q", s.Object)
		}
	case OpUnroot:
		if strings.TrimSpace(s.Root) == "" {
			add("drops a root without a name")
		}
	case OpPromote:
		if !known[s.Object] {
			add("promotes the unknown object %q", s.Object)
		}
	case OpFinalizer:
		if !known[s.Object] {
			add("registers a finalizer for the unknown object %q", s.Object)
		}
		if strings.TrimSpace(s.Name) == "" {
			add("registers a finalizer without a name")
		}
	}
	return problems
}

// Build turns a document into a heap and returns the name to slot mapping.
func (d Document) Build() (*heap.Heap, map[string]int, error) {
	if err := d.Validate(); err != nil {
		return nil, nil, err
	}
	h, err := heap.New(d.Capacity)
	if err != nil {
		return nil, nil, err
	}
	slots := map[string]int{}
	// Objects are allocated with nil fields first, so a document may describe a
	// cycle without ordering its objects.
	for _, spec := range d.Objects {
		blanks := make([]int, len(spec.Fields))
		for index := range blanks {
			blanks[index] = heap.Nil
		}
		kind := spec.Kind
		if kind == "" {
			kind = "object"
		}
		id, err := h.Allocate(spec.Name, kind, spec.Bytes, blanks)
		if err != nil {
			return nil, nil, err
		}
		object := h.Object(id)
		if spec.Generation == "old" {
			object.Generation = heap.Old
		}
		object.Age = spec.Age
		object.Pinned = spec.Pinned
		slots[spec.Name] = id
	}
	for _, spec := range d.Objects {
		for index, field := range spec.Fields {
			if field == "" || field == "nil" {
				continue
			}
			if err := h.Store(slots[spec.Name], index, slots[field]); err != nil {
				return nil, nil, err
			}
		}
	}
	for _, name := range sortedKeys(d.Roots) {
		if err := h.AddRoot(name, slots[d.Roots[name]]); err != nil {
			return nil, nil, err
		}
	}
	if err := h.Validate(); err != nil {
		return nil, nil, err
	}
	return h, slots, nil
}

// Promotion returns the promotion age the document asks for, or zero when it does
// not ask.
func (d Document) Promotion() int { return d.PromotionAge }

// Name renders a label for reports.
func (d Document) Name() string {
	if strings.TrimSpace(d.Label) != "" {
		return d.Label
	}
	return "scenario"
}

// sortedKeys returns the keys of a string map in order.
func sortedKeys(values map[string]string) []string {
	out := make([]string, 0, len(values))
	for key := range values {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
