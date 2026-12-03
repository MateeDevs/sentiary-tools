package sentiary

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/MateeDevs/sentiary-tools/go/internal/download"
)

func TestMultipartExportValidation(t *testing.T) {
	const media = "multipart/form-data; boundary=example"
	file := func(id, data string) string {
		return "--example\r\nContent-Disposition: form-data; name=\"" + id + "\"; filename=\"../unsafe\"\r\nContent-Type: application/octet-stream\r\n\r\n" + data + "\r\n"
	}
	manifest := func(json string) string {
		return "--example\r\nContent-Disposition: form-data; name=\"manifest\"\r\n\r\n" + json + "\r\n"
	}
	const end = "--example--\r\n"
	files := map[string]download.File{"a": {}, "b": {}}
	data := file("b", "") + file("a", "\xff\x00")
	good := manifest(`{"successes":["a","b"],"errors":{}}`)
	t.Run("maps out of order binary and empty parts by ID", func(t *testing.T) {
		got, err := readExportParts(strings.NewReader(data+good+end), media, files)
		if err != nil || len(got) != 2 || !bytes.Equal(got["a"], []byte{255, 0}) || len(got["b"]) != 0 {
			t.Fatalf("incorrect contents: %x %v", got, err)
		}
	})
	t.Run("rejects a truncated HTTP body after the closing MIME boundary", func(t *testing.T) {
		wire := data + good + end
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", fmt.Sprint(len(wire)+1))
			_, _ = io.WriteString(w, wire)
		}))
		defer server.Close()
		response, err := server.Client().Get(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		got, err := readExportParts(response.Body, media, files)
		if got != nil || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("published incomplete HTTP response: %x, %v", got, err)
		}
	})
	for _, test := range []struct{ name, wire, message string }{
		{"missing manifest", data + end, "missing its manifest"},
		{"incomplete boundary", data + good + "--exam", ""},
		{"truncated binary", strings.TrimSuffix(file("a", "payload"), "\r\n"), ""},
		{"after manifest", data + good + file("a", "") + end, "final boundary"},
		{"duplicate file", data + file("a", "again") + good + end, "duplicate export part"},
		{"unknown file", file("other", "") + good + end, "unexpected export part"},
		{"missing file", file("a", "") + good + end, "manifest success"},
		{"missing status", data + manifest(`{"successes":["a"],"errors":{}}`) + end, "cover every"},
		{"duplicate success", data + manifest(`{"successes":["b","a","a"],"errors":{}}`) + end, "duplicate manifest success"},
		{"duplicate errors", file("a", "") + manifest(`{"successes":["a"],"errors":{"b":"one","b":"two"}}`) + end, "duplicate manifest error"},
		{"duplicate field", data + manifest(`{"successes":[],"successes":["a","b"],"errors":{}}`) + end, "duplicate manifest successes"},
		{"overlap", data + manifest(`{"successes":["a","b"],"errors":{"a":"failed"}}`) + end, "unexpected manifest error"},
		{"unknown error", data + manifest(`{"successes":["a","b"],"errors":{"other":"failed"}}`) + end, "unexpected manifest error"},
		{"partial failure", file("a", "valid") + manifest(`{"successes":["a"],"errors":{"b":"missing required translation"}}`) + end, "missing required translation"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("TMPDIR", dir)
			got, err := readExportParts(strings.NewReader(test.wire), media, files)
			if err == nil || got != nil || !strings.Contains(err.Error(), test.message) {
				t.Fatalf("expected failure %q, got %v, %v", test.message, got, err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 0 {
				t.Fatalf("staging left behind: %v, %v", entries, err)
			}
		})
	}
}
