// Package report renders collector results as deterministic text.
//
// Column widths come from the cells themselves, never from a terminal size or a
// locale, so two runs over the same result produce byte-identical output that can
// be diffed between collectors.
package report

import (
	"fmt"
	"strings"

	"Reclaimer/internal/copying"
	"Reclaimer/internal/finalize"
	"Reclaimer/internal/generational"
	"Reclaimer/internal/heap"
	"Reclaimer/internal/machine"
	"Reclaimer/internal/marksweep"
	"Reclaimer/internal/refcount"
)

// Table is a fixed-width text table.
type Table struct {
	Header []string
	Rows   [][]string
}

// Render lays the table out with two spaces between columns.
func (t Table) Render() string {
	widths := make([]int, len(t.Header))
	for index, cell := range t.Header {
		widths[index] = len(cell)
	}
	for _, row := range t.Rows {
		for index, cell := range row {
			if index >= len(widths) {
				continue
			}
			if len(cell) > widths[index] {
				widths[index] = len(cell)
			}
		}
	}
	var builder strings.Builder
	writeRow := func(cells []string) {
		parts := make([]string, 0, len(cells))
		for index, cell := range cells {
			width := 0
			if index < len(widths) {
				width = widths[index]
			}
			parts = append(parts, pad(cell, width))
		}
		builder.WriteString(strings.TrimRight(strings.Join(parts, "  "), " "))
		builder.WriteString("\n")
	}
	writeRow(t.Header)
	separators := make([]string, len(widths))
	for index, width := range widths {
		separators[index] = strings.Repeat("-", width)
	}
	writeRow(separators)
	for _, row := range t.Rows {
		writeRow(row)
	}
	return builder.String()
}

// pad right-pads a cell to width.
func pad(cell string, width int) string {
	if len(cell) >= width {
		return cell
	}
	return cell + strings.Repeat(" ", width-len(cell))
}

// Stats renders a heap census.
func Stats(stats heap.Stats) string {
	table := Table{Header: []string{"measure", "value"}}
	rows := [][2]any{
		{"capacity", stats.Capacity},
		{"live objects", stats.Live},
		{"free slots", stats.Free},
		{"live bytes", stats.Bytes},
		{"roots", stats.Roots},
		{"reachable", stats.Reachable},
		{"unreachable", stats.Unreachable},
		{"young", stats.Young},
		{"old", stats.Old},
		{"cycles", stats.Cycles},
	}
	for _, row := range rows {
		table.Rows = append(table.Rows, []string{row[0].(string), fmt.Sprintf("%d", row[1].(int))})
	}
	return table.Render()
}

// Graph renders the object graph with reachability.
func Graph(h *heap.Heap) string {
	live := h.ReachableSet()
	table := Table{Header: []string{"slot", "label", "kind", "bytes", "gen", "age", "reachable", "roots", "fields"}}
	for _, id := range h.IDs() {
		object := h.Object(id)
		fields := make([]string, 0, len(object.Fields))
		for _, field := range object.Fields {
			if field == heap.Nil {
				fields = append(fields, "nil")
				continue
			}
			fields = append(fields, fmt.Sprintf("#%d", field))
		}
		table.Rows = append(table.Rows, []string{
			fmt.Sprintf("#%d", id),
			object.Label,
			object.Kind,
			fmt.Sprintf("%d", object.Bytes),
			object.Generation.String(),
			fmt.Sprintf("%d", object.Age),
			fmt.Sprintf("%t", live[id]),
			strings.Join(h.RootsPointingAt(id), ","),
			strings.Join(fields, ","),
		})
	}
	out := table.Render()
	if cycles := h.Cycles(); len(cycles) > 0 {
		out += "\ncycles:\n"
		for _, cycle := range cycles {
			out += "  " + renderPath(cycle) + "\n"
		}
	}
	if unreachable := h.Unreachable(); len(unreachable) > 0 {
		out += "\nunreachable: " + renderSlots(unreachable) + "\n"
	}
	return out
}

// MarkSweep renders a mark and sweep result.
func MarkSweep(result marksweep.Result) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "collector: mark-sweep\n")
	fmt.Fprintf(&builder, "marked: %s\n", renderSlots(result.Marked))
	fmt.Fprintf(&builder, "swept: %s\n", renderSlots(result.Swept))
	fmt.Fprintf(&builder, "live objects: %d -> %d\n", result.SlotsBefore, result.SlotsAfter)
	fmt.Fprintf(&builder, "live bytes: %d -> %d (freed %d)\n", result.BytesBefore, result.BytesAfter, result.BytesFreed)
	fmt.Fprintf(&builder, "explanation: %s\n", result.Explanation)
	if len(result.Events) > 0 {
		builder.WriteString("\n")
		table := Table{Header: []string{"phase", "slot", "label", "detail"}}
		for _, event := range result.Events {
			table.Rows = append(table.Rows, []string{
				string(event.Phase), fmt.Sprintf("#%d", event.Object), event.Label, event.Detail,
			})
		}
		builder.WriteString(table.Render())
	}
	return builder.String()
}

// Copying renders an evacuation result.
func Copying(from *heap.Heap, result copying.Result) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "collector: copying\n")
	fmt.Fprintf(&builder, "evacuated: %d object(s)\n", len(result.Order))
	fmt.Fprintf(&builder, "abandoned: %s\n", renderSlots(result.Abandoned))
	fmt.Fprintf(&builder, "live objects: %d -> %d\n", result.SlotsBefore, result.SlotsAfter)
	fmt.Fprintf(&builder, "live bytes: %d -> %d (freed %d)\n", result.BytesBefore, result.BytesAfter, result.BytesFreed)
	fmt.Fprintf(&builder, "compacted: %t\n", result.Compacted)
	fmt.Fprintf(&builder, "explanation: %s\n", result.Explanation)
	builder.WriteString("\n")
	table := Table{Header: []string{"from", "to", "label", "shared in from-space"}}
	shared := map[int]bool{}
	for _, id := range copying.SharedObjects(from) {
		shared[id] = true
	}
	for _, source := range result.Order {
		object := from.Object(source)
		label := "<gone>"
		if object != nil {
			label = object.Label
		}
		table.Rows = append(table.Rows, []string{
			fmt.Sprintf("#%d", source),
			fmt.Sprintf("#%d", result.Forwarded[source]),
			label,
			fmt.Sprintf("%t", shared[source]),
		})
	}
	builder.WriteString(table.Render())
	builder.WriteString("\nto-space:\n")
	builder.WriteString(Graph(result.ToSpace))
	return builder.String()
}

// Generational renders a minor or major collection result.
func Generational(collector *generational.Collector, result generational.Result) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "collector: generational (%s)\n", result.Kind)
	fmt.Fprintf(&builder, "promotion age: %d\n", collector.PromotionAge())
	fmt.Fprintf(&builder, "scanned sources: %s\n", renderSlots(result.Scanned))
	fmt.Fprintf(&builder, "remembered set: %s\n", renderSlots(result.RememberedSet))
	fmt.Fprintf(&builder, "survived: %s\n", renderSlots(result.Survived))
	fmt.Fprintf(&builder, "collected: %s\n", renderSlots(result.Collected))
	fmt.Fprintf(&builder, "promoted: %s\n", renderSlots(result.Promoted))
	fmt.Fprintf(&builder, "live bytes: %d -> %d (freed %d)\n", result.BytesBefore, result.BytesAfter, result.BytesFreed)
	fmt.Fprintf(&builder, "generations after: %d young, %d old\n", result.YoungAfter, result.OldAfter)
	fmt.Fprintf(&builder, "write barrier: %d hit(s) over %d check(s)\n",
		collector.BarrierHits(), collector.BarrierChecks())
	if missing := collector.MissingBarriers(); len(missing) > 0 {
		fmt.Fprintf(&builder, "missing barriers: %s\n", renderSlots(missing))
	}
	fmt.Fprintf(&builder, "explanation: %s\n", result.Explanation)
	builder.WriteString("\n")
	builder.WriteString(Graph(collector.Heap()))
	return builder.String()
}

// RefCount renders a reference counting result.
func RefCount(h *heap.Heap, result refcount.Result) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "collector: reference counting\n")
	fmt.Fprintf(&builder, "freed: %s\n", renderSlots(result.Freed))
	fmt.Fprintf(&builder, "cyclic garbage: %s\n", renderSlots(result.Cyclic))
	fmt.Fprintf(&builder, "leaked: %s\n", renderSlots(result.Leaked))
	fmt.Fprintf(&builder, "live bytes: %d -> %d (freed %d)\n", result.BytesBefore, result.BytesAfter, result.BytesFreed)
	fmt.Fprintf(&builder, "explanation: %s\n", result.Explanation)
	builder.WriteString("\n")
	table := Table{Header: []string{"slot", "label", "count", "roots", "internal"}}
	for _, id := range h.IDs() {
		object := h.Object(id)
		table.Rows = append(table.Rows, []string{
			fmt.Sprintf("#%d", id),
			object.Label,
			fmt.Sprintf("%d", result.Counts[id]),
			fmt.Sprintf("%d", h.RootReferences(id)),
			fmt.Sprintf("%d", h.InternalReferences(id)),
		})
	}
	builder.WriteString(table.Render())
	if len(result.Cycles) > 0 {
		builder.WriteString("\nremaining cycles:\n")
		for _, cycle := range result.Cycles {
			builder.WriteString("  " + renderPath(cycle) + "\n")
		}
	}
	return builder.String()
}

// Finalizers renders the finalizer registry and the last run.
func Finalizers(queue *finalize.Queue, discovery finalize.Discovery, run finalize.RunResult) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "queued: %s\n", renderSlots(discovery.Queued))
	fmt.Fprintf(&builder, "collectable: %s\n", renderSlots(discovery.Collectable))
	fmt.Fprintf(&builder, "ran: %s\n", renderSlots(run.Ran))
	fmt.Fprintf(&builder, "resurrected: %s\n", renderSlots(run.Resurrected))
	fmt.Fprintf(&builder, "runs so far: %d, resurrections so far: %d\n", queue.Runs(), queue.Resurrections())
	fmt.Fprintf(&builder, "discovery: %s\n", discovery.Explanation)
	fmt.Fprintf(&builder, "run: %s\n", run.Explanation)
	builder.WriteString("\n")
	table := Table{Header: []string{"slot", "finalizer", "state", "resurrects as"}}
	for _, registration := range queue.Registered() {
		table.Rows = append(table.Rows, []string{
			fmt.Sprintf("#%d", registration.Object),
			registration.Name,
			string(registration.State),
			registration.Resurrect,
		})
	}
	builder.WriteString(table.Render())
	return builder.String()
}

// Run renders a replayed program.
func Run(result machine.Result) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "steps: %d\n", len(result.Records))
	fmt.Fprintf(&builder, "minor collections: %d\n", result.MinorRuns)
	fmt.Fprintf(&builder, "major collections: %d\n", result.MajorRuns)
	fmt.Fprintf(&builder, "write barrier hits: %d\n", result.BarrierHits)
	fmt.Fprintf(&builder, "remembered set: %s\n", renderSlots(result.Remembered))
	if len(result.MissedBarrier) > 0 {
		fmt.Fprintf(&builder, "missing barriers: %s\n", renderSlots(result.MissedBarrier))
	}
	fmt.Fprintf(&builder, "explanation: %s\n", result.Explanation)
	builder.WriteString("\n")
	table := Table{Header: []string{"step", "op", "live", "bytes", "young", "old", "rem", "freed", "detail"}}
	for _, record := range result.Records {
		table.Rows = append(table.Rows, []string{
			fmt.Sprintf("%d", record.Index),
			record.Op,
			fmt.Sprintf("%d", record.Live),
			fmt.Sprintf("%d", record.Bytes),
			fmt.Sprintf("%d", record.Young),
			fmt.Sprintf("%d", record.Old),
			fmt.Sprintf("%d", record.Remembered),
			renderSlots(record.Freed),
			record.Detail,
		})
	}
	builder.WriteString(table.Render())
	builder.WriteString("\n")
	builder.WriteString(Stats(result.Snapshot))
	return builder.String()
}

// renderSlots renders a slot list, or a dash when it is empty.
func renderSlots(ids []int) string {
	if len(ids) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, fmt.Sprintf("#%d", id))
	}
	return strings.Join(parts, ", ")
}

// renderPath renders a cycle as an arrow separated path back to its start.
func renderPath(ids []int) string {
	if len(ids) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(ids)+1)
	for _, id := range ids {
		parts = append(parts, fmt.Sprintf("#%d", id))
	}
	parts = append(parts, fmt.Sprintf("#%d", ids[0]))
	return strings.Join(parts, " -> ")
}
