package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"testing"
)

// Each callback describes the outcome of rendering one requested selection.
func batchFixture(t *testing.T, r *http.Request, render roundTripFunc) (*http.Response, error) {
	t.Helper()
	var batch struct {
		Files []json.RawMessage `json:"files"`
	}
	if err := json.NewDecoder(r.Body).Decode(&batch); err != nil || len(batch.Files) == 0 {
		t.Fatalf("invalid batch: %v", err)
	}
	var content bytes.Buffer
	writer := multipart.NewWriter(&content)
	successes := []string{}
	errorsByID := map[string]string{}
	for _, raw := range batch.Files {
		var selection struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &selection); err != nil || selection.ID == "" {
			t.Fatalf("invalid selection: %s", raw)
		}
		item := r.Clone(r.Context())
		item.Body = io.NopCloser(bytes.NewReader(raw))
		response, err := render(item)
		if err != nil {
			return nil, err
		}
		if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusBadRequest {
			return response, nil
		}
		data, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil {
			return nil, err
		}
		if response.StatusCode == http.StatusBadRequest {
			errorsByID[selection.ID] = string(data)
			continue
		}
		successes = append(successes, selection.ID)
		part, err := writer.CreateFormFile(selection.ID, "fixture.bin")
		if err != nil {
			return nil, err
		}
		if _, err = part.Write(data); err != nil {
			return nil, err
		}
	}
	manifest, _ := json.Marshal(map[string]any{"successes": successes, "errors": errorsByID})
	if err := writer.WriteField("manifest", string(manifest)); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	response := textResponse(r, content.String())
	response.Header.Set("Content-Type", writer.FormDataContentType())
	return response, nil
}

func serveBatchFixture(t *testing.T, w http.ResponseWriter, r *http.Request, content string) {
	t.Helper()
	response, err := batchFixture(t, r, func(item *http.Request) (*http.Response, error) { return textResponse(item, content), nil })
	if err != nil {
		t.Error(err)
		return
	}
	defer response.Body.Close()
	w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
	_, _ = io.Copy(w, response.Body)
}
