// Package cli is the Reclaimer command surface.
//
// Exit codes are part of the contract: 0 means the command ran and the heap came
// out consistent, 1 means the command could not run, and 2 means it ran and found
// something wrong. A collector that returns success while it has just freed a live
// object is useless in a script, so a failed invariant check, a leaked cycle and a
// missing write barrier entry all produce 2.
package cli

import (
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"Reclaimer/internal/copying"
	"Reclaimer/internal/finalize"
	"Reclaimer/internal/generational"
	"Reclaimer/internal/machine"
	"Reclaimer/internal/marksweep"
	"Reclaimer/internal/refcount"
	"Reclaimer/internal/report"
	"Reclaimer/internal/scenario"
	"Reclaimer/internal/strictjson"
)

// Version identifies the build.
const Version = "reclaimer 1.0.0"

// Exit codes.
const (
	ExitOK      = 0
	ExitFailure = 1
	ExitFinding = 2
)

// options holds the parsed flags shared by the subcommands.
type options struct {
	input     string
	collector string
	phase     string
	format    string
	out       string
	trace     bool
	cycles    bool
	promotion int
}

// Run dispatches one invocation.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return ExitFailure
	}
	switch args[0] {
	case "version", "--version", "-v":
		fmt.Fprintln(stdout, Version)
		fmt.Fprintln(stdout, "study tool only: a teaching model of garbage collection, not a runtime")
		return ExitOK
	case "help", "--help", "-h":
		usage(stdout)
		return ExitOK
	case "catalogue":
		fmt.Fprintln(stdout, "collectors: "+strings.Join([]string{"copying", "generational", "mark-sweep", "refcount"}, ", "))
		fmt.Fprintln(stdout, "generational phases: major, minor")
		fmt.Fprintln(stdout, "operations: "+joinOperations())
		return ExitOK
	}
	command := args[0]
	known := map[string]bool{
		"validate": true, "graph": true, "collect": true, "generational": true,
		"finalizers": true, "run": true, "audit": true,
	}
	if !known[command] {
		fmt.Fprintf(stderr, "unknown command %q\n", command)
		usage(stderr)
		return ExitFailure
	}
	opts, err := parse(command, args[1:])
	if err != nil {
		fmt.Fprintln(stderr, err)
		return ExitFailure
	}
	document, err := scenario.Load(opts.input)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return ExitFailure
	}
	code, text, err := dispatch(command, document, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return ExitFailure
	}
	if err := emit(opts, text, stdout); err != nil {
		fmt.Fprintln(stderr, err)
		return ExitFailure
	}
	return code
}

// parse reads the flags for one subcommand.
func parse(command string, args []string) (options, error) {
	opts := options{format: "text", collector: "mark-sweep", phase: "minor"}
	set := flag.NewFlagSet("reclaimer "+command, flag.ContinueOnError)
	set.SetOutput(io.Discard)
	set.StringVar(&opts.input, "in", "", "scenario document")
	set.StringVar(&opts.collector, "collector", "mark-sweep", "mark-sweep, copying or refcount")
	set.StringVar(&opts.phase, "phase", "minor", "minor or major")
	set.StringVar(&opts.format, "format", "text", "text or json")
	set.StringVar(&opts.out, "out", "", "write output to a file")
	set.BoolVar(&opts.trace, "trace", false, "record one event per marked and swept object")
	set.BoolVar(&opts.cycles, "cycles", false, "let reference counting reclaim cycles")
	set.IntVar(&opts.promotion, "promotion-age", 0, "minor collections survived before promotion")
	if err := set.Parse(args); err != nil {
		return options{}, fmt.Errorf("%s: %w", command, err)
	}
	if set.NArg() > 0 {
		return options{}, fmt.Errorf("%s: unexpected argument %q", command, set.Arg(0))
	}
	if strings.TrimSpace(opts.input) == "" {
		return options{}, fmt.Errorf("%s: -in is required", command)
	}
	if opts.format != "text" && opts.format != "json" {
		return options{}, fmt.Errorf("%s: format must be text or json", command)
	}
	if opts.promotion < 0 {
		return options{}, fmt.Errorf("%s: promotion age cannot be negative", command)
	}
	return opts, nil
}

// dispatch runs one subcommand and returns its exit code and rendered output.
func dispatch(command string, document scenario.Document, opts options) (int, string, error) {
	switch command {
	case "validate":
		return runValidate(document, opts)
	case "graph":
		return runGraph(document, opts)
	case "collect":
		return runCollect(document, opts)
	case "generational":
		return runGenerational(document, opts)
	case "finalizers":
		return runFinalizers(document, opts)
	case "run":
		return runProgram(document, opts)
	case "audit":
		return runAudit(document, opts)
	default:
		return ExitFailure, "", fmt.Errorf("unknown command %q", command)
	}
}

// runValidate reports that a document loaded and what it describes.
func runValidate(document scenario.Document, opts options) (int, string, error) {
	h, names, err := document.Build()
	if err != nil {
		return ExitFailure, "", err
	}
	payload := map[string]any{
		"schema_version": document.SchemaVersion,
		"label":          document.Name(),
		"objects":        len(document.Objects),
		"roots":          len(document.Roots),
		"program_steps":  len(document.Program),
		"slots":          names,
		"snapshot":       h.Snapshot(),
		"ok":             true,
	}
	if opts.format == "json" {
		text, err := renderJSON(payload)
		return ExitOK, text, err
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "schema: %s\n", document.SchemaVersion)
	fmt.Fprintf(&builder, "label: %s\n", document.Name())
	fmt.Fprintf(&builder, "objects: %d\n", len(document.Objects))
	fmt.Fprintf(&builder, "roots: %d\n", len(document.Roots))
	fmt.Fprintf(&builder, "program steps: %d\n", len(document.Program))
	fmt.Fprintf(&builder, "ok: true\n\n")
	builder.WriteString(report.Stats(h.Snapshot()))
	return ExitOK, builder.String(), nil
}

// runGraph renders the initial object graph.
func runGraph(document scenario.Document, opts options) (int, string, error) {
	h, _, err := document.Build()
	if err != nil {
		return ExitFailure, "", err
	}
	if opts.format == "json" {
		payload := map[string]any{
			"snapshot":    h.Snapshot(),
			"reachable":   h.Reachable(),
			"unreachable": h.Unreachable(),
			"cycles":      h.Cycles(),
		}
		text, err := renderJSON(payload)
		return ExitOK, text, err
	}
	return ExitOK, report.Graph(h) + "\n" + report.Stats(h.Snapshot()), nil
}

// runCollect runs one whole-heap collector.
func runCollect(document scenario.Document, opts options) (int, string, error) {
	h, _, err := document.Build()
	if err != nil {
		return ExitFailure, "", err
	}
	switch opts.collector {
	case "mark-sweep":
		result, err := marksweep.Collect(h, marksweep.Options{Trace: opts.trace})
		if err != nil {
			return ExitFailure, "", err
		}
		code := ExitOK
		finding := marksweep.Verify(h, result)
		if finding != nil {
			code = ExitFinding
		}
		if opts.format == "json" {
			text, err := renderJSON(map[string]any{
				"result":   result,
				"snapshot": h.Snapshot(),
				"finding":  describeFinding(finding),
			})
			return code, text, err
		}
		return code, report.MarkSweep(result) + "\n" + report.Graph(h) + findingLine(finding), nil
	case "copying":
		before := h.Clone()
		result, err := copying.Collect(h)
		if err != nil {
			return ExitFailure, "", err
		}
		code := ExitOK
		finding := copying.Verify(before, result)
		if finding != nil {
			code = ExitFinding
		}
		if opts.format == "json" {
			text, err := renderJSON(map[string]any{
				"result":   result,
				"snapshot": result.ToSpace.Snapshot(),
				"finding":  describeFinding(finding),
			})
			return code, text, err
		}
		return code, report.Copying(before, result) + findingLine(finding), nil
	case "refcount":
		result, err := refcount.Collect(h, refcount.Options{CollectCycles: opts.cycles})
		if err != nil {
			return ExitFailure, "", err
		}
		code := ExitOK
		finding := refcount.Verify(h)
		if finding == nil && len(result.Leaked) > 0 {
			finding = fmt.Errorf("%d unreachable object(s) were not reclaimed: %v",
				len(result.Leaked), result.Leaked)
		}
		if finding != nil {
			code = ExitFinding
		}
		if opts.format == "json" {
			text, err := renderJSON(map[string]any{
				"result":   result,
				"snapshot": h.Snapshot(),
				"finding":  describeFinding(finding),
			})
			return code, text, err
		}
		return code, report.RefCount(h, result) + findingLine(finding), nil
	default:
		return ExitFailure, "", fmt.Errorf("unsupported collector %q; try mark-sweep, copying or refcount", opts.collector)
	}
}

// runGenerational runs a minor or major collection over the initial heap.
func runGenerational(document scenario.Document, opts options) (int, string, error) {
	h, _, err := document.Build()
	if err != nil {
		return ExitFailure, "", err
	}
	age := opts.promotion
	if age == 0 {
		age = document.Promotion()
	}
	if age == 0 {
		age = generational.DefaultPromotionAge
	}
	collector, err := generational.New(h, age)
	if err != nil {
		return ExitFailure, "", err
	}
	collector.RebuildRemembered()
	var result generational.Result
	switch opts.phase {
	case "minor":
		result, err = collector.Minor()
	case "major":
		result, err = collector.Major(opts.trace)
	default:
		return ExitFailure, "", fmt.Errorf("unsupported phase %q; try minor or major", opts.phase)
	}
	if err != nil {
		return ExitFailure, "", err
	}
	code := ExitOK
	finding := collector.Verify(result)
	if finding != nil {
		code = ExitFinding
	}
	if opts.format == "json" {
		text, err := renderJSON(map[string]any{
			"result":           result,
			"snapshot":         h.Snapshot(),
			"remembered":       collector.Remembered(),
			"missing_barriers": collector.MissingBarriers(),
			"finding":          describeFinding(finding),
		})
		return code, text, err
	}
	return code, report.Generational(collector, result) + findingLine(finding), nil
}

// runFinalizers discovers finalizable objects, runs their finalizers and reports.
func runFinalizers(document scenario.Document, opts options) (int, string, error) {
	h, names, err := document.Build()
	if err != nil {
		return ExitFailure, "", err
	}
	queue := finalize.NewQueue()
	for _, step := range document.Program {
		if step.Op != scenario.OpFinalizer {
			continue
		}
		id, ok := names[step.Object]
		if !ok {
			return ExitFailure, "", fmt.Errorf("there is no object named %q", step.Object)
		}
		if err := queue.Register(h, id, step.Name, step.Resurrect); err != nil {
			return ExitFailure, "", err
		}
	}
	if len(queue.Registered()) == 0 {
		return ExitFailure, "", fmt.Errorf("this scenario registers no finalizer")
	}
	discovery := queue.Discover(h)
	run, err := queue.Run(h)
	if err != nil {
		return ExitFailure, "", err
	}
	code := ExitOK
	finding := queue.Verify(h)
	if finding != nil {
		code = ExitFinding
	}
	if opts.format == "json" {
		text, err := renderJSON(map[string]any{
			"discovery": discovery,
			"run":       run,
			"registry":  queue.Registered(),
			"snapshot":  h.Snapshot(),
			"finding":   describeFinding(finding),
		})
		return code, text, err
	}
	return code, report.Finalizers(queue, discovery, run) + findingLine(finding), nil
}

// runProgram replays the scenario program.
func runProgram(document scenario.Document, opts options) (int, string, error) {
	h, names, err := document.Build()
	if err != nil {
		return ExitFailure, "", err
	}
	if len(document.Program) == 0 {
		return ExitFailure, "", fmt.Errorf("this scenario carries no program to run")
	}
	age := opts.promotion
	if age == 0 {
		age = document.Promotion()
	}
	engine, err := machine.New(h, names, age)
	if err != nil {
		return ExitFailure, "", err
	}
	result, err := engine.Run(document.Program)
	if err != nil {
		return ExitFailure, "", err
	}
	code := ExitOK
	finding := h.Validate()
	if finding == nil && len(result.MissedBarrier) > 0 {
		finding = fmt.Errorf("old object(s) %v point into the young generation without a remembered set entry",
			result.MissedBarrier)
	}
	if finding != nil {
		code = ExitFinding
	}
	if opts.format == "json" {
		text, err := renderJSON(map[string]any{
			"result":  result,
			"finding": describeFinding(finding),
		})
		return code, text, err
	}
	return code, report.Run(result) + findingLine(finding), nil
}

// runAudit checks the heap invariants without collecting anything.
func runAudit(document scenario.Document, opts options) (int, string, error) {
	h, _, err := document.Build()
	if err != nil {
		return ExitFailure, "", err
	}
	findings := []string{}
	if err := h.Validate(); err != nil {
		findings = append(findings, err.Error())
	}
	collector, err := generational.New(h, generational.DefaultPromotionAge)
	if err != nil {
		return ExitFailure, "", err
	}
	collector.RebuildRemembered()
	for _, id := range collector.MissingBarriers() {
		findings = append(findings, fmt.Sprintf("old slot %d points into the young generation without a remembered set entry", id))
	}
	for _, id := range h.Unreachable() {
		findings = append(findings, fmt.Sprintf("slot %d is occupied but unreachable", id))
	}
	sort.Strings(findings)
	code := ExitOK
	if len(findings) > 0 {
		code = ExitFinding
	}
	if opts.format == "json" {
		text, err := renderJSON(map[string]any{
			"findings": findings,
			"snapshot": h.Snapshot(),
			"ok":       len(findings) == 0,
		})
		return code, text, err
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "findings: %d\n", len(findings))
	for _, finding := range findings {
		fmt.Fprintf(&builder, "  %s\n", finding)
	}
	builder.WriteString("\n")
	builder.WriteString(report.Stats(h.Snapshot()))
	return code, builder.String(), nil
}

// describeFinding renders a finding for a JSON payload.
func describeFinding(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// findingLine appends a finding to a text report.
func findingLine(err error) string {
	if err == nil {
		return "\nfinding: none\n"
	}
	return "\nfinding: " + err.Error() + "\n"
}

// renderJSON encodes a payload.
func renderJSON(payload any) (string, error) {
	data, err := strictjson.Encode(payload)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// emit writes text to the chosen destination.
func emit(opts options, text string, stdout io.Writer) error {
	if strings.TrimSpace(opts.out) == "" {
		_, err := io.WriteString(stdout, text)
		return err
	}
	return os.WriteFile(opts.out, []byte(text), 0o640)
}

// joinOperations renders the scenario operations as a stable list.
func joinOperations() string {
	names := make([]string, 0, len(scenario.Operations()))
	for _, operation := range scenario.Operations() {
		names = append(names, string(operation))
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// usage prints the command surface.
func usage(writer io.Writer) {
	fmt.Fprintln(writer, Version)
	fmt.Fprintln(writer, "study tool only: a teaching model of garbage collection, not a runtime")
	fmt.Fprintln(writer, "")
	fmt.Fprintln(writer, "usage: reclaimer <command> -in <scenario.json> [flags]")
	fmt.Fprintln(writer, "")
	commands := []string{
		"validate      load a scenario and report what it describes",
		"graph         render the object graph with reachability and cycles",
		"collect       run mark-sweep, copying or reference counting over the heap",
		"generational  run a minor or major collection and show the remembered set",
		"finalizers    discover finalizable objects, run their finalizers and report",
		"run           replay the scenario program step by step",
		"audit         check the heap invariants without collecting anything",
		"catalogue     list the collectors, phases and operations",
	}
	sort.Strings(commands)
	for _, line := range commands {
		fmt.Fprintln(writer, "  "+line)
	}
	fmt.Fprintln(writer, "")
	fmt.Fprintln(writer, "exit codes: 0 consistent, 1 could not run, 2 ran and found a problem")
}
