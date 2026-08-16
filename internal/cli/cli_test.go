package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const treeScenario = `{
  "schema_version": "reclaimer/v1",
  "label": "a shared leaf and a detached branch",
  "capacity": 16,
  "objects": [
    {"name": "root", "kind": "node", "bytes": 10, "fields": ["left", "right"]},
    {"name": "left", "kind": "node", "bytes": 10, "fields": ["leaf", "nil"]},
    {"name": "right", "kind": "node", "bytes": 10, "fields": ["leaf", "nil"]},
    {"name": "leaf", "kind": "buffer", "bytes": 100, "fields": []},
    {"name": "orphan", "kind": "node", "bytes": 20, "fields": ["dropped"]},
    {"name": "dropped", "kind": "buffer", "bytes": 50, "fields": []}
  ],
  "roots": {"stack": "root"}
}
`

const cycleScenario = `{
  "schema_version": "reclaimer/v1",
  "capacity": 12,
  "objects": [
    {"name": "held", "bytes": 10, "fields": ["nil"]},
    {"name": "a", "bytes": 20, "fields": ["b"]},
    {"name": "b", "bytes": 20, "fields": ["a"]}
  ],
  "roots": {"stack": "held"}
}
`

const generationScenario = `{
  "schema_version": "reclaimer/v1",
  "capacity": 16,
  "promotion_age": 2,
  "objects": [
    {"name": "cache", "bytes": 10, "fields": ["entry"], "generation": "old", "age": 5},
    {"name": "entry", "bytes": 100, "fields": [], "generation": "young"},
    {"name": "scratch", "bytes": 50, "fields": [], "generation": "young"}
  ],
  "roots": {"globals": "cache"}
}
`

const finalizerScenario = `{
  "schema_version": "reclaimer/v1",
  "capacity": 12,
  "objects": [
    {"name": "session", "bytes": 10, "fields": ["nil"]},
    {"name": "handle", "kind": "file", "bytes": 20, "fields": []}
  ],
  "roots": {"stack": "session"},
  "program": [
    {"op": "finalizer", "object": "handle", "name": "close-handle", "resurrect_as": "zombie"}
  ]
}
`

const programScenario = `{
  "schema_version": "reclaimer/v1",
  "capacity": 24,
  "promotion_age": 2,
  "objects": [
    {"name": "globals", "bytes": 10, "fields": ["nil", "nil"]}
  ],
  "roots": {"globals": "globals"},
  "program": [
    {"op": "allocate", "name": "fresh", "kind": "buffer", "bytes": 64, "fields": []},
    {"op": "minor", "note": "the fresh buffer was never rooted"},
    {"op": "major"}
  ]
}
`

func write(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "scenario.json")
	if err := os.WriteFile(path, []byte(body), 0o640); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

func invoke(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := Run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestNoArgumentsFails(t *testing.T) {
	code, _, stderr := invoke()
	if code != ExitFailure {
		t.Fatalf("exit = %d, want %d", code, ExitFailure)
	}
	if !strings.Contains(stderr, "usage:") {
		t.Errorf("stderr must carry the usage:\n%s", stderr)
	}
}

func TestVersionAndHelpSucceed(t *testing.T) {
	for _, name := range []string{"version", "--version", "-v"} {
		code, stdout, _ := invoke(name)
		if code != ExitOK || !strings.Contains(stdout, Version) {
			t.Errorf("%s exited %d with %q", name, code, stdout)
		}
		if !strings.Contains(stdout, "study tool only") {
			t.Errorf("%s must state the scope of the tool", name)
		}
	}
	for _, name := range []string{"help", "--help", "-h"} {
		code, stdout, _ := invoke(name)
		if code != ExitOK || !strings.Contains(stdout, "usage:") {
			t.Errorf("%s exited %d with %q", name, code, stdout)
		}
	}
}

func TestCatalogueListsTheClosedSets(t *testing.T) {
	code, stdout, _ := invoke("catalogue")
	if code != ExitOK {
		t.Fatalf("exit = %d", code)
	}
	for _, want := range []string{"collectors:", "mark-sweep", "copying", "refcount", "generational phases:", "operations:", "allocate"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("catalogue is missing %q:\n%s", want, stdout)
		}
	}
}

func TestUnknownCommandAndFlagsFail(t *testing.T) {
	if code, _, stderr := invoke("compact"); code != ExitFailure || !strings.Contains(stderr, "unknown command") {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
	path := write(t, treeScenario)
	if code, _, _ := invoke("graph", "-in", path, "-nope"); code != ExitFailure {
		t.Error("an unknown flag must be refused")
	}
	if code, _, stderr := invoke("graph", "-in", path, "extra"); code != ExitFailure || !strings.Contains(stderr, "unexpected argument") {
		t.Errorf("a surplus argument must be refused, exit = %d, stderr = %q", code, stderr)
	}
	if code, _, _ := invoke("graph"); code != ExitFailure {
		t.Error("-in is required")
	}
	if code, _, _ := invoke("graph", "-in", path, "-format", "yaml"); code != ExitFailure {
		t.Error("an unsupported format must be refused")
	}
	if code, _, _ := invoke("graph", "-in", path, "-promotion-age", "-1"); code != ExitFailure {
		t.Error("a negative promotion age must be refused")
	}
	if code, _, _ := invoke("graph", "-in", filepath.Join(t.TempDir(), "absent.json")); code != ExitFailure {
		t.Error("a missing document must be refused")
	}
}

func TestValidateReportsWhatTheScenarioDescribes(t *testing.T) {
	code, stdout, stderr := invoke("validate", "-in", write(t, treeScenario))
	if code != ExitOK {
		t.Fatalf("exit = %d (%s)", code, stderr)
	}
	for _, want := range []string{"schema: reclaimer/v1", "objects: 6", "roots: 1", "ok: true", "live objects"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("validate output is missing %q:\n%s", want, stdout)
		}
	}
}

func TestGraphShowsReachabilityAndCycles(t *testing.T) {
	code, stdout, stderr := invoke("graph", "-in", write(t, cycleScenario))
	if code != ExitOK {
		t.Fatalf("exit = %d (%s)", code, stderr)
	}
	for _, want := range []string{"reachable", "cycles:", "unreachable:"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("graph output is missing %q:\n%s", want, stdout)
		}
	}
}

func TestMarkSweepCollectsTheUnreachableBranch(t *testing.T) {
	code, stdout, stderr := invoke("collect", "-in", write(t, treeScenario), "-collector", "mark-sweep", "-trace")
	if code != ExitOK {
		t.Fatalf("exit = %d (%s)", code, stderr)
	}
	for _, want := range []string{"collector: mark-sweep", "swept:", "finding: none", "phase"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("output is missing %q:\n%s", want, stdout)
		}
	}
	if !strings.Contains(stdout, "reclaimed 70 byte(s)") {
		t.Errorf("the detached branch is 70 bytes:\n%s", stdout)
	}
}

func TestCopyingCompactsTheSurvivors(t *testing.T) {
	code, stdout, stderr := invoke("collect", "-in", write(t, treeScenario), "-collector", "copying")
	if code != ExitOK {
		t.Fatalf("exit = %d (%s)", code, stderr)
	}
	for _, want := range []string{"collector: copying", "compacted: true", "to-space:", "finding: none"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("output is missing %q:\n%s", want, stdout)
		}
	}
}

func TestReferenceCountingLeaksACycleUntilAskedToCollectIt(t *testing.T) {
	path := write(t, cycleScenario)
	code, stdout, _ := invoke("collect", "-in", path, "-collector", "refcount")
	if code != ExitFinding {
		t.Fatalf("exit = %d, want %d when a cycle is left behind", code, ExitFinding)
	}
	if !strings.Contains(stdout, "leaked:") || !strings.Contains(stdout, "finding:") {
		t.Errorf("output = \n%s", stdout)
	}
	code, stdout, stderr := invoke("collect", "-in", path, "-collector", "refcount", "-cycles")
	if code != ExitOK {
		t.Fatalf("exit = %d (%s)", code, stderr)
	}
	if !strings.Contains(stdout, "finding: none") {
		t.Errorf("with cycle collection there is nothing to report:\n%s", stdout)
	}
}

func TestCollectRefusesAnUnknownCollector(t *testing.T) {
	code, _, stderr := invoke("collect", "-in", write(t, treeScenario), "-collector", "compacting")
	if code != ExitFailure {
		t.Fatalf("exit = %d, want %d", code, ExitFailure)
	}
	if !strings.Contains(stderr, "unsupported collector") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestGenerationalMinorKeepsAYoungObjectHeldByAnOldOne(t *testing.T) {
	code, stdout, stderr := invoke("generational", "-in", write(t, generationScenario), "-phase", "minor")
	if code != ExitOK {
		t.Fatalf("exit = %d (%s)", code, stderr)
	}
	for _, want := range []string{"collector: generational (minor)", "remembered set: #0", "collected: #2", "finding: none"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("output is missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "missing barriers:") {
		t.Errorf("a correct run reports no missing barrier:\n%s", stdout)
	}
}

func TestGenerationalMajorSweepsBothGenerations(t *testing.T) {
	code, stdout, stderr := invoke("generational", "-in", write(t, generationScenario), "-phase", "major", "-trace")
	if code != ExitOK {
		t.Fatalf("exit = %d (%s)", code, stderr)
	}
	if !strings.Contains(stdout, "collector: generational (major)") {
		t.Errorf("output = \n%s", stdout)
	}
}

func TestGenerationalRefusesAnUnknownPhase(t *testing.T) {
	code, _, stderr := invoke("generational", "-in", write(t, generationScenario), "-phase", "incremental")
	if code != ExitFailure {
		t.Fatalf("exit = %d, want %d", code, ExitFailure)
	}
	if !strings.Contains(stderr, "unsupported phase") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestPromotionAgeFlagOverridesTheDocument(t *testing.T) {
	path := write(t, generationScenario)
	_, stdout, _ := invoke("generational", "-in", path, "-phase", "minor", "-promotion-age", "1")
	if !strings.Contains(stdout, "promotion age: 1") {
		t.Errorf("the flag must win:\n%s", stdout)
	}
	_, stdout, _ = invoke("generational", "-in", path, "-phase", "minor")
	if !strings.Contains(stdout, "promotion age: 2") {
		t.Errorf("the document value must be used:\n%s", stdout)
	}
}

func TestFinalizersRunAndResurrect(t *testing.T) {
	code, stdout, stderr := invoke("finalizers", "-in", write(t, finalizerScenario))
	if code != ExitOK {
		t.Fatalf("exit = %d (%s)", code, stderr)
	}
	for _, want := range []string{"queued: #1", "ran: #1", "resurrected: #1", "close-handle", "zombie", "finding: none"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("output is missing %q:\n%s", want, stdout)
		}
	}
}

func TestFinalizersRefusesAScenarioWithoutOne(t *testing.T) {
	code, _, stderr := invoke("finalizers", "-in", write(t, treeScenario))
	if code != ExitFailure {
		t.Fatalf("exit = %d, want %d", code, ExitFailure)
	}
	if !strings.Contains(stderr, "registers no finalizer") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestRunReplaysTheProgram(t *testing.T) {
	code, stdout, stderr := invoke("run", "-in", write(t, programScenario))
	if code != ExitOK {
		t.Fatalf("exit = %d (%s)", code, stderr)
	}
	for _, want := range []string{"steps: 3", "minor collections: 1", "major collections: 1", "allocate", "minor", "major", "finding: none"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("output is missing %q:\n%s", want, stdout)
		}
	}
}

func TestRunRefusesAScenarioWithoutAProgram(t *testing.T) {
	code, _, stderr := invoke("run", "-in", write(t, treeScenario))
	if code != ExitFailure {
		t.Fatalf("exit = %d, want %d", code, ExitFailure)
	}
	if !strings.Contains(stderr, "no program") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestAuditReportsUnreachableObjects(t *testing.T) {
	code, stdout, _ := invoke("audit", "-in", write(t, treeScenario))
	if code != ExitFinding {
		t.Fatalf("exit = %d, want %d for a heap holding garbage", code, ExitFinding)
	}
	if !strings.Contains(stdout, "occupied but unreachable") {
		t.Errorf("output = \n%s", stdout)
	}
}

func TestAuditIsQuietOnACleanHeap(t *testing.T) {
	clean := `{
  "schema_version": "reclaimer/v1",
  "capacity": 8,
  "objects": [{"name": "a", "bytes": 10, "fields": ["nil"]}],
  "roots": {"stack": "a"}
}
`
	code, stdout, stderr := invoke("audit", "-in", write(t, clean))
	if code != ExitOK {
		t.Fatalf("exit = %d (%s)", code, stderr)
	}
	if !strings.Contains(stdout, "findings: 0") {
		t.Errorf("output = \n%s", stdout)
	}
}

func TestJSONFormatIsMachineReadable(t *testing.T) {
	cases := map[string]string{
		"validate":     treeScenario,
		"graph":        treeScenario,
		"collect":      treeScenario,
		"generational": generationScenario,
		"finalizers":   finalizerScenario,
		"run":          programScenario,
		"audit":        treeScenario,
	}
	for command, body := range cases {
		_, stdout, stderr := invoke(command, "-in", write(t, body), "-format", "json")
		if stdout == "" {
			t.Errorf("%s produced no JSON (%s)", command, stderr)
			continue
		}
		var payload map[string]json.RawMessage
		if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
			t.Errorf("%s did not produce a JSON object: %v", command, err)
		}
	}
}

func TestOutFlagWritesToAFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "scenario.json")
	if err := os.WriteFile(path, []byte(treeScenario), 0o640); err != nil {
		t.Fatalf("write: %v", err)
	}
	target := filepath.Join(dir, "out.txt")
	code, stdout, stderr := invoke("graph", "-in", path, "-out", target)
	if code != ExitOK {
		t.Fatalf("exit = %d (%s)", code, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout must stay empty when -out is given, got %q", stdout)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(data), "reachable") {
		t.Errorf("file = \n%s", data)
	}
}

func TestAnInvalidScenarioIsRefused(t *testing.T) {
	code, _, stderr := invoke("graph", "-in", write(t, `{"schema_version":"reclaimer/v1","capacity":0,"objects":[]}`+"\n"))
	if code != ExitFailure {
		t.Fatalf("exit = %d, want %d", code, ExitFailure)
	}
	if stderr == "" {
		t.Error("the refusal must be explained")
	}
}

func TestOutputIsByteIdenticalBetweenRuns(t *testing.T) {
	path := write(t, treeScenario)
	_, first, _ := invoke("collect", "-in", path, "-collector", "copying")
	_, second, _ := invoke("collect", "-in", path, "-collector", "copying")
	if first != second {
		t.Fatal("two runs over the same scenario must produce identical output")
	}
}
