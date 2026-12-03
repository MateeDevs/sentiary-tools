package sentiary

import (
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/MateeDevs/sentiary-tools/go/internal/download"
)

func TestResourceExportPostsValuesAndPreservesBytes(t *testing.T) {
	content := []byte{0, 255, 10}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/batch/project/export" || r.URL.RawQuery != "" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("If-None-Match") != "" {
			t.Errorf("incorrect request: %+v", r)
		}
		var batch struct {
			Files []struct {
				ID             string   `json:"id"`
				IncludeMissing bool     `json:"includeMissingTranslations"`
				Format         string   `json:"format"`
				Languages      []string `json:"languages"`
				Keys           []string `json:"keys"`
				Required       []string `json:"requiredKeys"`
				Plurals        []string `json:"pluralBases"`
			} `json:"files"`
		}
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&batch); err != nil {
			t.Error(err)
		}
		if len(batch.Files) != 1 || batch.Files[0].ID != "file" {
			t.Fatal("expected standalone file")
		}
		body := batch.Files[0]
		if body.Format != "android" || !reflect.DeepEqual(body.Keys, []string{"count"}) || !reflect.DeepEqual(body.Required, body.Keys) || !reflect.DeepEqual(body.Plurals, body.Keys) {
			t.Errorf("wrong payload: %+v", body)
		}
		writer := multipart.NewWriter(w)
		w.Header().Set("Content-Type", writer.FormDataContentType())
		f, _ := writer.CreateFormFile("file", "export.bin")
		_, _ = f.Write(content)
		_ = writer.WriteField("manifest", `{"successes":["file"],"errors":{}}`)
		_ = writer.Close()
	}))
	defer server.Close()
	keys := []string{"count"}
	repo := NewDownloadRepository(Config{BaseURL: server.URL}, server.Client())
	response, err := repo.ExportFiles(context.Background(), download.Project{ID: "project", APIKey: "key"}, map[string]download.File{"file": {
		Format: "android", Layout: download.PerLanguage, Languages: []string{"en"},
		Options: download.ExportOptions{Keys: &keys, RequiredKeys: keys, PluralBases: keys},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(content, response["file"]) {
		t.Fatal("server bytes changed")
	}
}

func TestResourceExportFailureDoesNotFallback(t *testing.T) {
	for _, test := range []struct {
		name string
		file download.File
	}{
		{"default", download.File{Format: "json", Layout: download.PerLanguage, Languages: []string{"en"}}},
		{"extended", download.File{Format: "json", Layout: download.PerLanguage, Languages: []string{"en"}, Options: download.ExportOptions{Contexts: []string{"screen"}}}},
		{"combined", download.File{Format: "xcstrings", Layout: download.Combined, Languages: []string{"en", "cs"}, SourceLanguage: "en"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/batch/p/export" {
					t.Error("unexpected fallback")
				}
				http.Error(w, "resource export endpoint required", http.StatusNotFound)
			}))
			defer server.Close()
			repo := NewDownloadRepository(Config{BaseURL: server.URL}, server.Client())
			_, err := repo.ExportFiles(context.Background(), download.Project{ID: "p", APIKey: "key"}, map[string]download.File{"file": test.file})
			if err == nil || !strings.Contains(err.Error(), "requires backend POST resource export") {
				t.Fatalf("unclear unsupported endpoint error: %v", err)
			}
			if calls != 1 {
				t.Fatal("retried failed export")
			}
		})
	}
}

func TestBatchTimeoutAllowsOneBudgetPerFile(t *testing.T) {
	const perFile = 30 * time.Second
	stop := errors.New("deadline inspected")
	httpClient := &http.Client{Timeout: perFile, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		deadline, ok := r.Context().Deadline()
		if !ok || time.Until(deadline) <= perFile || time.Until(deadline) > 2*perFile {
			t.Errorf("unexpected deadline for two files: %v", deadline)
		}
		return nil, stop
	})}
	repo := NewDownloadRepository(Config{BaseURL: "https://api.test"}, httpClient)
	file := download.File{Format: "json", Layout: download.PerLanguage, Languages: []string{"en"}}
	_, err := repo.ExportFiles(t.Context(), download.Project{ID: "project", APIKey: "key"}, map[string]download.File{"a": file, "b": file})
	if !errors.Is(err, stop) || httpClient.Timeout != perFile {
		t.Fatalf("shared timeout = %s, error = %v", httpClient.Timeout, err)
	}
}
