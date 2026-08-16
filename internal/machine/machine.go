// Package machine replays a scenario program against a heap.
//
// The machine exists so a collector can be watched rather than merely invoked. It
// runs every operation through the generational collector's write barrier, keeps a
// finalizer queue alongside, and records one line per step with the heap census
// that followed it. Nothing here decides policy; it only sequences the operations
// the scenario asked for and reports what each one did.
package machine

import (
	"fmt"
	"sort"
	"strings"

	"Reclaimer/internal/finalize"
	"Reclaimer/internal/generational"
	"Reclaimer/internal/heap"
	"Reclaimer/internal/marksweep"
	"Reclaimer/internal/scenario"
)

// Record is one executed step.
type Record struct {
	Index      int    `json:"index"`
	Op         string `json:"op"`
	Detail     string `json:"detail"`
	Live       int    `json:"live_objects"`
	Bytes      int    `json:"live_bytes"`
	Young      int    `json:"young"`
	Old        int    `json:"old"`
	Remembered int    `json:"remembered"`
	Freed      []int  `json:"freed,omitempty"`
	Promoted   []int  `json:"promoted,omitempty"`
	Note       string `json:"note,omitempty"`
}

// Result is the outcome of a whole run.
type Result struct {
	Records       []Record                `json:"records"`
	Names         map[string]int          `json:"slots"`
	Snapshot      heap.Stats              `json:"snapshot"`
	Remembered    []int                   `json:"remembered_set"`
	MissedBarrier []int                   `json:"missing_barriers"`
	Finalizers    []finalize.Registration `json:"finalizers"`
	MinorRuns     int                     `json:"minor_runs"`
	MajorRuns     int                     `json:"major_runs"`
	BarrierHits   int                     `json:"barrier_hits"`
	Explanation   string                  `json:"explanation"`
}

// Machine holds the state a run needs.
type Machine struct {
	collector *generational.Collector
	queue     *finalize.Queue
	names     map[string]int
	records   []Record
}

// New builds a machine over an already built heap.
func New(h *heap.Heap, names map[string]int, promotionAge int) (*Machine, error) {
	if promotionAge <= 0 {
		promotionAge = generational.DefaultPromotionAge
	}
	collector, err := generational.New(h, promotionAge)
	if err != nil {
		return nil, err
	}
	// The document may describe old objects that already point into the young
	// generation, so the remembered set is seeded from the initial heap rather than
	// starting empty.
	collector.RebuildRemembered()
	copied := make(map[string]int, len(names))
	for name, id := range names {
		copied[name] = id
	}
	return &Machine{collector: collector, queue: finalize.NewQueue(), names: copied, records: []Record{}}, nil
}

// Collector exposes the generational collector.
func (m *Machine) Collector() *generational.Collector { return m.collector }

// Queue exposes the finalizer queue.
func (m *Machine) Queue() *finalize.Queue { return m.queue }

// Heap exposes the heap under test.
func (m *Machine) Heap() *heap.Heap { return m.collector.Heap() }

// Slot resolves an object name to a slot.
func (m *Machine) Slot(name string) (int, error) {
	id, ok := m.names[name]
	if !ok {
		return heap.Nil, fmt.Errorf("there is no object named %q", name)
	}
	if !m.Heap().Occupied(id) {
		return heap.Nil, fmt.Errorf("object %q lived in slot %d, which has been freed", name, id)
	}
	return id, nil
}

// Run executes a program and returns the record of what happened.
func (m *Machine) Run(program []scenario.Step) (Result, error) {
	for index, step := range program {
		record, err := m.step(index, step)
		if err != nil {
			return Result{}, fmt.Errorf("program[%d] %s: %w", index, step.Op, err)
		}
		m.records = append(m.records, record)
	}
	return m.result(), nil
}

// step executes one operation.
func (m *Machine) step(index int, step scenario.Step) (Record, error) {
	record := Record{Index: index, Op: string(step.Op), Note: step.Note}
	switch step.Op {
	case scenario.OpAllocate:
		fields, err := m.resolveFields(step.Fields)
		if err != nil {
			return record, err
		}
		kind := step.Kind
		if kind == "" {
			kind = "object"
		}
		id, err := m.collector.Allocate(step.Name, kind, step.Bytes, fields)
		if err != nil {
			return record, err
		}
		m.names[step.Name] = id
		record.Detail = fmt.Sprintf("allocated %q in slot %d with %d field(s)", step.Name, id, len(fields))
	case scenario.OpStore:
		id, err := m.Slot(step.Object)
		if err != nil {
			return record, err
		}
		target := heap.Nil
		if step.Target != "" && step.Target != "nil" {
			target, err = m.Slot(step.Target)
			if err != nil {
				return record, err
			}
		}
		before := m.collector.BarrierHits()
		if err := m.collector.Store(id, step.Field, target); err != nil {
			return record, err
		}
		recorded := ""
		if m.collector.BarrierHits() > before {
			recorded = ", recorded by the write barrier"
		}
		record.Detail = fmt.Sprintf("stored %s into %q field %d%s",
			describeTarget(step.Target), step.Object, step.Field, recorded)
	case scenario.OpClear:
		id, err := m.Slot(step.Object)
		if err != nil {
			return record, err
		}
		if err := m.collector.Store(id, step.Field, heap.Nil); err != nil {
			return record, err
		}
		record.Detail = fmt.Sprintf("cleared %q field %d", step.Object, step.Field)
	case scenario.OpRoot:
		id, err := m.Slot(step.Object)
		if err != nil {
			return record, err
		}
		if err := m.Heap().AddRoot(step.Root, id); err != nil {
			return record, err
		}
		record.Detail = fmt.Sprintf("bound root %q to %q", step.Root, step.Object)
	case scenario.OpUnroot:
		if err := m.Heap().DropRoot(step.Root); err != nil {
			return record, err
		}
		record.Detail = fmt.Sprintf("dropped root %q", step.Root)
	case scenario.OpPromote:
		id, err := m.Slot(step.Object)
		if err != nil {
			return record, err
		}
		if err := m.collector.Promote(id); err != nil {
			return record, err
		}
		record.Detail = fmt.Sprintf("promoted %q to the old generation", step.Object)
	case scenario.OpFinalizer:
		id, err := m.Slot(step.Object)
		if err != nil {
			return record, err
		}
		if err := m.queue.Register(m.Heap(), id, step.Name, step.Resurrect); err != nil {
			return record, err
		}
		record.Detail = fmt.Sprintf("registered finalizer %q for %q", step.Name, step.Object)
	case scenario.OpMinor:
		outcome, err := m.collector.Minor()
		if err != nil {
			return record, err
		}
		record.Freed = outcome.Collected
		record.Promoted = outcome.Promoted
		record.Detail = outcome.Explanation
	case scenario.OpMajor:
		outcome, err := m.collector.Major(false)
		if err != nil {
			return record, err
		}
		record.Freed = outcome.Collected
		record.Detail = outcome.Explanation
	case scenario.OpCollect:
		discovery := m.queue.Discover(m.Heap())
		outcome, err := marksweep.Collect(m.Heap(), marksweep.Options{Trace: false})
		if err != nil {
			return record, err
		}
		record.Freed = outcome.Swept
		record.Detail = fmt.Sprintf("%s; %s", discovery.Explanation, outcome.Explanation)
		m.collector.RebuildRemembered()
	default:
		return record, fmt.Errorf("unsupported operation %q", step.Op)
	}
	m.census(&record)
	return record, nil
}

// resolveFields turns object names into slots.
func (m *Machine) resolveFields(names []string) ([]int, error) {
	out := make([]int, 0, len(names))
	for _, name := range names {
		if name == "" || name == "nil" {
			out = append(out, heap.Nil)
			continue
		}
		id, err := m.Slot(name)
		if err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, nil
}

// census fills the occupancy fields of a record.
func (m *Machine) census(record *Record) {
	stats := m.Heap().Snapshot()
	record.Live = stats.Live
	record.Bytes = stats.Bytes
	record.Young = stats.Young
	record.Old = stats.Old
	record.Remembered = len(m.collector.Remembered())
}

// result assembles the run report.
func (m *Machine) result() Result {
	out := Result{
		Records:       m.records,
		Names:         map[string]int{},
		Snapshot:      m.Heap().Snapshot(),
		Remembered:    m.collector.Remembered(),
		MissedBarrier: m.collector.MissingBarriers(),
		Finalizers:    m.queue.Registered(),
		MinorRuns:     m.collector.MinorRuns(),
		MajorRuns:     m.collector.MajorRuns(),
		BarrierHits:   m.collector.BarrierHits(),
	}
	for name, id := range m.names {
		if m.Heap().Occupied(id) {
			out.Names[name] = id
		}
	}
	out.Explanation = fmt.Sprintf("ran %d step(s): %d minor and %d major collection(s), %d object(s) and %d byte(s) live, %d remembered old object(s)",
		len(m.records), out.MinorRuns, out.MajorRuns, out.Snapshot.Live, out.Snapshot.Bytes, len(out.Remembered))
	return out
}

// LiveNames returns the object names still occupying a slot, in order.
func (m *Machine) LiveNames() []string {
	out := []string{}
	for name, id := range m.names {
		if m.Heap().Occupied(id) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// describeTarget renders a store target for a record line.
func describeTarget(name string) string {
	if strings.TrimSpace(name) == "" || name == "nil" {
		return "nil"
	}
	return fmt.Sprintf("%q", name)
}
