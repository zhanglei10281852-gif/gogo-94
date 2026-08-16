// Package strictjson is the only JSON entry point in Reclaimer.
//
// Decoding is strict by construction: an unknown member is an error, a second
// top-level value is an error, and an empty document is an error. A heap
// description that silently ignored a renamed field would build a different object
// graph from the one the author wrote down, and every collector answer after that
// would be about the wrong heap.
package strictjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// Decode strictly decodes a single JSON document from data into target.
func Decode(data []byte, target any) error {
	trimmed := bytes.TrimSpace(stripBOM(data))
	if len(trimmed) == 0 {
		return errors.New("document is empty")
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("document carries a second top-level value")
		}
		return fmt.Errorf("trailing content: %w", err)
	}
	return nil
}

// DecodeFile reads and strictly decodes one JSON document.
func DecodeFile(path string, target any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if err := Decode(data, target); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// Encode renders value as indented JSON with a trailing newline and without HTML
// escaping, which keeps stored documents byte-comparable between runs.
func Encode(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

// stripBOM removes a leading UTF-8 byte order mark.
func stripBOM(data []byte) []byte {
	return bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
}

// Describe renders a decoding error with the document kind for report output.
func Describe(kind string, err error) string {
	if err == nil {
		return kind + ": ok"
	}
	return kind + ": " + strings.TrimSpace(err.Error())
}
