package sentiary

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"os"
	"slices"
	"strings"

	"github.com/MateeDevs/sentiary-tools/go/internal/download"
)

// File bytes stay in a private staging directory until the complete response is verified.
func readExportParts(body io.Reader, contentType string, files map[string]download.File) (map[string][]byte, error) {
	media, params, err := mime.ParseMediaType(contentType)
	if err != nil || media != "multipart/form-data" || params["boundary"] == "" {
		return nil, fmt.Errorf("expected a multipart/form-data export response with a boundary")
	}
	dir, err := os.MkdirTemp("", "sentiary-export-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	transport := &exportResponseReader{Reader: body}
	reader := multipart.NewReader(transport, params["boundary"])
	staged := map[string]string{}
	for {
		part, err := reader.NextRawPart()
		if err != nil {
			if err == io.EOF {
				return nil, fmt.Errorf("export response is missing its manifest")
			}
			return nil, fmt.Errorf("read multipart export: %w", err)
		}
		id := part.FormName()
		if id == "manifest" {
			if part.FileName() != "" {
				return nil, fmt.Errorf("export manifest must be a form field")
			}
			if err := validateExportManifest(part, files, staged); err != nil {
				return nil, err
			}
			if _, err := reader.NextRawPart(); err != io.EOF {
				return nil, fmt.Errorf("expected final boundary after export manifest")
			}
			// MIME ends at its closing boundary, which can arrive before an HTTP or decompression error.
			if _, err := io.Copy(io.Discard, transport); err != nil {
				return nil, fmt.Errorf("complete export response: %w", err)
			}
			break
		}
		if _, ok := files[id]; !ok {
			return nil, fmt.Errorf("unexpected export part %q", id)
		}
		if _, ok := staged[id]; ok {
			return nil, fmt.Errorf("duplicate export part %q", id)
		}
		if part.FileName() == "" {
			return nil, fmt.Errorf("export %q is missing a filename", id)
		}
		if _, _, err := mime.ParseMediaType(part.Header.Get("Content-Type")); err != nil {
			return nil, fmt.Errorf("export %q has an invalid media type: %w", id, err)
		}
		file, err := os.CreateTemp(dir, "part-*")
		if err != nil {
			return nil, err
		}
		_, copyErr := io.Copy(file, part)
		closeErr := file.Close()
		if copyErr != nil {
			return nil, fmt.Errorf("read export %q: %w", id, copyErr)
		}
		if closeErr != nil {
			return nil, closeErr
		}
		staged[id] = file.Name()
	}
	contents := make(map[string][]byte, len(staged))
	for id, path := range staged {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		contents[id] = data
	}
	return contents, nil
}

// A multipart reader can buffer the final bytes together with a transport error.
type exportResponseReader struct {
	io.Reader
	terminal error
}

func (r *exportResponseReader) Read(p []byte) (int, error) {
	if r.terminal != nil {
		return 0, r.terminal
	}
	n, err := r.Reader.Read(p)
	r.terminal = err
	return n, err
}

func validateExportManifest(part *multipart.Part, files map[string]download.File, staged map[string]string) error {
	var successes []string
	var errorsByID exportErrors
	decoder := json.NewDecoder(part)
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return fmt.Errorf("expected export manifest object")
	}
	for decoder.More() {
		field, err := decoder.Token()
		if err != nil {
			return err
		}
		switch field {
		case "successes":
			if successes != nil {
				return fmt.Errorf("duplicate manifest successes")
			}
			if err := decoder.Decode(&successes); err != nil {
				return err
			}
			if successes == nil {
				return fmt.Errorf("expected manifest successes list")
			}
		case "errors":
			if errorsByID != nil {
				return fmt.Errorf("duplicate manifest errors")
			}
			if err := decoder.Decode(&errorsByID); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unexpected export manifest field %q", field)
		}
	}
	if _, err := decoder.Token(); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("expected one complete export manifest")
	}
	if successes == nil || errorsByID == nil {
		return fmt.Errorf("export manifest requires successes and errors")
	}
	seen := map[string]bool{}
	for _, id := range successes {
		if _, ok := staged[id]; !ok || seen[id] {
			return fmt.Errorf("unexpected or duplicate manifest success %q", id)
		}
		seen[id] = true
	}
	var messages []string
	for _, id := range slices.Sorted(maps.Keys(errorsByID)) {
		file, ok := files[id]
		if _, sent := staged[id]; !ok || sent {
			return fmt.Errorf("unexpected manifest error %q", id)
		}
		seen[id] = true
		messages = append(messages, fmt.Sprintf("%s (%s %s): %s", id, file.Format, strings.Join(file.Languages, ","), errorsByID[id]))
	}
	if len(seen) != len(files) {
		return fmt.Errorf("export manifest does not cover every requested file")
	}
	if len(messages) > 0 {
		return fmt.Errorf("export failed: %s", strings.Join(messages, "; "))
	}
	return nil
}

type exportErrors map[string]string

// Reject repeated IDs in the errors object before the JSON decoder overwrites them.
func (errorsByID *exportErrors) UnmarshalJSON(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return fmt.Errorf("expected an object of export errors")
	}
	values := exportErrors{}
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return err
		}
		id := key.(string)
		if _, found := values[id]; found {
			return fmt.Errorf("duplicate manifest error %q", id)
		}
		var message *string
		if err := decoder.Decode(&message); err != nil {
			return err
		}
		if message == nil {
			return fmt.Errorf("expected error message for %q", id)
		}
		values[id] = *message
	}
	if _, err := decoder.Token(); err != nil {
		return err
	}
	*errorsByID = values
	return nil
}
