package sentiary

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/MateeDevs/sentiary-tools/go/internal/download"
)

// DownloadRepository supplies project metadata and exports for configured pulls.
type DownloadRepository struct {
	config Config
	http   *http.Client
}

func NewDownloadRepository(config Config, httpClient *http.Client) *DownloadRepository {
	return &DownloadRepository{config: config, http: httpClient}
}

func (repository *DownloadRepository) client(project download.Project) *Client {
	config := repository.config
	config.APIKey = project.APIKey
	return NewClient(config, repository.http)
}

func (repository *DownloadRepository) Languages(ctx context.Context, project download.Project) (languages []string, err error) {
	defer func() { err = redactCredential(err, project.APIKey) }()
	info, err := repository.client(project).GetProjectBatchInfo(ctx, project.ID)
	return info.Languages, err
}

func (repository *DownloadRepository) Server() string {
	return repository.client(download.Project{}).config.BaseURL
}

func (repository *DownloadRepository) State(ctx context.Context, project download.Project) (state download.State, err error) {
	defer func() { err = redactCredential(err, project.APIKey) }()
	info, err := repository.client(project).GetProjectBatchInfo(ctx, project.ID)
	if err != nil {
		return state, err
	}
	state.Languages = info.Languages
	if info.TermsLastModified != nil {
		modified, err := time.Parse(time.RFC3339Nano, *info.TermsLastModified)
		if err != nil {
			return state, fmt.Errorf("invalid termsLastModified: %w", err)
		}
		state.TermsLastModified = &modified
	}
	return state, nil
}

func (repository *DownloadRepository) ExportFiles(ctx context.Context, project download.Project, files map[string]download.File) (map[string][]byte, error) {
	client := repository.client(project)
	// Preserve the per-file time budget when several exports share one HTTP response.
	batchHTTP := *client.http
	batchHTTP.Timeout *= time.Duration(len(files))
	client.http = &batchHTTP
	return client.exportFiles(ctx, project.ID, files)
}

func (client *Client) ExportStrings(ctx context.Context, input ExportInput) ([]byte, error) {
	projectID, err := client.projectID(input.ProjectID)
	if err != nil {
		return nil, err
	}
	file := download.File{
		Format:         strings.ToLower(strings.TrimSpace(input.Format)),
		Languages:      []string{strings.TrimSpace(input.LanguageID)},
		Layout:         download.PerLanguage,
		IncludeMissing: input.IncludeMissingTranslations,
	}
	contents, err := client.exportFiles(ctx, projectID, map[string]download.File{"file": file})
	return contents["file"], err
}

var exportID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type exportFile struct {
	ID             string   `json:"id"`
	Format         string   `json:"format"`
	Languages      []string `json:"languages"`
	SourceLanguage string   `json:"sourceLanguage,omitempty"`
	IncludeMissing bool     `json:"includeMissingTranslations"`
	*download.ExportOptions
}

func makeExportFile(id string, file download.File) (exportFile, error) {
	if id == "manifest" || !exportID.MatchString(id) {
		return exportFile{}, fmt.Errorf("invalid export ID %q", id)
	}
	if err := file.Options.Validate(file.Format); err != nil {
		return exportFile{}, err
	}
	format, ok := download.LookupFormat(file.Format)
	if !ok {
		return exportFile{}, fmt.Errorf("unsupported export format")
	}
	if err := download.ValidateLanguages(file.Languages); err != nil {
		return exportFile{}, err
	}
	switch file.Layout {
	case download.Combined:
		if err := format.ValidateCombined(file.SourceLanguage, file.Languages); err != nil {
			return exportFile{}, err
		}
	case download.PerLanguage:
		if len(file.Languages) != 1 {
			return exportFile{}, fmt.Errorf("per_language export requires one language")
		}
	default:
		return exportFile{}, fmt.Errorf("unsupported export layout")
	}
	payload := exportFile{ID: id, Format: file.Format, Languages: file.Languages, IncludeMissing: file.IncludeMissing, ExportOptions: file.Options.Canonical()}
	if file.Layout == download.Combined {
		payload.SourceLanguage = file.SourceLanguage
	}
	return payload, nil
}

func (client *Client) exportFiles(ctx context.Context, projectID string, files map[string]download.File) (contents map[string][]byte, err error) {
	defer func() { err = redactCredential(err, client.config.APIKey) }()
	endpoint, err := client.endpoint("batch", projectID, "export", nil)
	if err != nil {
		return nil, err
	}
	payload := struct {
		Files []exportFile `json:"files"`
	}{}
	for _, id := range slices.Sorted(maps.Keys(files)) {
		item, err := makeExportFile(id, files[id])
		if err != nil {
			return nil, err
		}
		payload.Files = append(payload.Files, item)
	}
	encoded, encodeErr := json.Marshal(payload)
	if encodeErr != nil {
		return nil, encodeErr
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return nil, err
	}
	if err = client.authorize(request, authAPIKey); err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "multipart/form-data")
	response, err := client.http.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusMethodNotAllowed {
			return nil, fmt.Errorf("export requires backend POST resource export support: HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(message)))
		}
		return nil, fmt.Errorf("export failed: HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(message)))
	}
	return readExportParts(response.Body, response.Header.Get("Content-Type"), files)
}

type credentialError struct {
	cause error
	key   string
}

func (err credentialError) Error() string {
	return strings.ReplaceAll(err.cause.Error(), err.key, "[redacted]")
}
func (err credentialError) Unwrap() error { return err.cause }

func redactCredential(err error, key string) error {
	if err == nil || key == "" {
		return err
	}
	return credentialError{cause: err, key: key}
}
