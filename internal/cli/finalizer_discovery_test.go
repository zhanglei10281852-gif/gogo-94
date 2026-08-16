package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mixedGarbageScenario holds unreachable objects of both kinds: one with a
// finalizer registered and two without. Ordinary garbage without a finalizer is the
// common case, so a collection has to cope with it.
const mixedGarbageScenario = `{
  "schema_version": "reclaimer/v1",
  "label": "garbage with and without finalizers",
  "capacity": 16,
  "objects": [
    {"name": "session", "kind": "node", "bytes": 10, "fields": ["nil"]},
    {"name": "handle", "kind": "file", "bytes": 20, "fields": []},
    {"name": "scratch", "kind": "buffer", "bytes": 64, "fields": ["temp"]},
    {"name": "temp", "kind": "buffer", "bytes": 32, "fields": []}
  ],
  "roots": {"stack": "session"},
  "program": [
    {"op": "finalizer", "object": "handle", "name": "close-handle"},
    {"op": "collect", "note": "scratch and temp carry no finalizer at all"}
  ]
}
`

// plainGarbageScenario has unreachable objects and one finalizer registered for an
// object that is still reachable, so discovery meets only unregistered garbage.
const plainGarbageScenario = `{
  "schema_version": "reclaimer/v1",
  "capacity": 12,
  "objects": [
    {"name": "session", "bytes": 10, "fields": ["nil"]},
    {"name": "orphan", "bytes": 40, "fields": []}
  ],
  "roots": {"stack": "session"},
  "program": [
    {"op": "finalizer", "object": "session", "name": "close-session"},
    {"op": "collect"}
  ]
}
`

func writeScenario(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "scenario.json")
	if err := os.WriteFile(path, []byte(body), 0o640); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

// TestCollectHandlesGarbageWithoutAFinalizer covers a collection over a heap whose
// garbage is a mixture: some of it is registered for finalization and some of it is
// nothing special. The unregistered objects must simply be reported as collectable
// and reclaimed.
func TestCollectHandlesGarbageWithoutAFinalizer(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"run", "-in", writeScenario(t, mixedGarbageScenario)}, &stdout, &stderr)
	if code != ExitOK {
		t.Fatalf("exit = %d, want %d (%s)", code, ExitOK, stderr.String())
	}
	text := stdout.String()
	if !strings.Contains(text, "queued for finalization") {
		t.Fatalf("the collect step must report its discovery:\n%s", text)
	}
	// One registered object is queued; the two buffers that carry no finalizer are
	// simply collectable.
	if !strings.Contains(text, "1 object(s) queued for finalization, 2 collectable now") {
		t.Fatalf("the discovery must count both kinds of garbage:\n%s", text)
	}
	if !strings.Contains(text, "swept 3 object(s)") {
		t.Fatalf("the three unreachable objects must be reclaimed:\n%s", text)
	}
	if !strings.Contains(text, "finding: none") {
		t.Fatalf("the heap must come out consistent:\n%s", text)
	}
}

// TestCollectOverGarbageThatHasNoFinalizerAtAll is the narrowest form of the same
// case: every unreachable object is unregistered.
func TestCollectOverGarbageThatHasNoFinalizerAtAll(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"run", "-in", writeScenario(t, plainGarbageScenario)}, &stdout, &stderr)
	if code != ExitOK {
		t.Fatalf("exit = %d, want %d (%s)", code, ExitOK, stderr.String())
	}
	text := stdout.String()
	if !strings.Contains(text, "0 object(s) queued for finalization") {
		t.Fatalf("nothing was registered for the garbage:\n%s", text)
	}
	if !strings.Contains(text, "1 collectable now") {
		t.Fatalf("the orphan must be reported as collectable:\n%s", text)
	}
	if !strings.Contains(text, "live objects  1") {
		t.Fatalf("only the rooted session should remain:\n%s", text)
	}
	if !strings.Contains(text, "finding: none") {
		t.Fatalf("the heap must come out consistent:\n%s", text)
	}
}

// TestFinalizersCommandOverAHeapWithPlainGarbage exercises the same discovery
// through the dedicated subcommand, which reports the registry as well.
func TestFinalizersCommandOverAHeapWithPlainGarbage(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"finalizers", "-in", writeScenario(t, mixedGarbageScenario)}, &stdout, &stderr)
	if code != ExitOK {
		t.Fatalf("exit = %d, want %d (%s)", code, ExitOK, stderr.String())
	}
	text := stdout.String()
	if !strings.Contains(text, "queued: #1") {
		t.Fatalf("the registered handle must be queued:\n%s", text)
	}
	if !strings.Contains(text, "collectable: #2, #3") {
		t.Fatalf("the two unregistered buffers must be collectable:\n%s", text)
	}
	if !strings.Contains(text, "close-handle") {
		t.Fatalf("the registry must be rendered:\n%s", text)
	}
}
