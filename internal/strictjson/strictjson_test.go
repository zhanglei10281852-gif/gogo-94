package strictjson

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type document struct {
	Label    string `json:"label"`
	Capacity int    `json:"capacity"`
}

func TestDecodeAcceptsAWellFormedDocument(t *testing.T) {
	var target document
	if err := Decode([]byte(`{"label":"a","capacity":8}`), &target); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if target.Label != "a" || target.Capacity != 8 {
		t.Fatalf("decoded %+v", target)
	}
}

func TestDecodeRefusesEmptyUnknownAndTrailingContent(t *testing.T) {
	var target document
	for _, body := range []string{"", "   ", "\n\t"} {
		if err := Decode([]byte(body), &target); err == nil {
			t.Errorf("an empty document (%q) must be refused", body)
		}
	}
	err := Decode([]byte(`{"label":"a","capacty":8}`), &target)
	if err == nil {
		t.Fatal("a misspelled member must be refused")
	}
	if !strings.Contains(err.Error(), "capacty") {
		t.Errorf("the error must name the member, got %v", err)
	}
	if err := Decode([]byte(`{"label":"a"}{"label":"b"}`), &target); err == nil {
		t.Error("a second top-level value must be refused")
	}
	if err := Decode([]byte(`{"label":"a"} [1]`), &target); err == nil {
		t.Error("trailing content must be refused")
	}
}

func TestDecodeStripsAByteOrderMarkAndTrailingWhitespace(t *testing.T) {
	var target document
	if err := Decode([]byte("\xef\xbb\xbf{\"label\":\"a\"}\n\n"), &target); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if target.Label != "a" {
		t.Fatalf("decoded %+v", target)
	}
}

func TestDecodeFileNamesTheDocument(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scenario.json")
	if err := os.WriteFile(path, []byte(`{"nope":1}`), 0o640); err != nil {
		t.Fatalf("write: %v", err)
	}
	var target document
	err := DecodeFile(path, &target)
	if err == nil {
		t.Fatal("an invalid document must be refused")
	}
	if !strings.Contains(err.Error(), "scenario.json") {
		t.Errorf("the error must name the file, got %v", err)
	}
	if err := DecodeFile(filepath.Join(t.TempDir(), "absent.json"), &target); err == nil {
		t.Error("a missing file must be refused")
	}
}

func TestEncodeIsIndentedStableAndDoesNotEscapeHTML(t *testing.T) {
	value := map[string]string{"label": "a<b>&c"}
	first, err := Encode(value)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	text := string(first)
	if !strings.Contains(text, "a<b>&c") {
		t.Fatalf("encoded %q, want the literal characters", text)
	}
	if !strings.Contains(text, "\n  ") || !strings.HasSuffix(text, "\n") {
		t.Fatalf("encoded %q, want indentation and a trailing newline", text)
	}
	second, err := Encode(value)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if string(first) != string(second) {
		t.Fatal("two encodings of the same value must be byte identical")
	}
}

func TestDescribeRendersTheDocumentKind(t *testing.T) {
	if got := Describe("scenario", nil); got != "scenario: ok" {
		t.Errorf("Describe = %q", got)
	}
	if got := Describe("scenario", os.ErrNotExist); !strings.HasPrefix(got, "scenario: ") {
		t.Errorf("Describe = %q", got)
	}
}
