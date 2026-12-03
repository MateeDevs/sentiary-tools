package sentiary

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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

func (repository *DownloadRepository) Export(ctx context.Context, project download.Project, file download.File) ([]byte, error) {
	return repository.client(project).export(ctx, project.ID, file)
}

func (client *Client) ExportStrings(ctx context.Context, input ExportInput) ([]byte, error) {
	projectID, err := client.projectID(input.ProjectID)
	if err != nil {
		return nil, err
	}
	file := download.File{
		Format:       strings.ToLower(strings.TrimSpace(input.Format)),
		Languages:    []string{strings.TrimSpace(input.LanguageID)},
		Layout:       download.PerLanguage,
		IncludeEmpty: input.IncludeEmptyTranslations,
	}
	return client.export(ctx, projectID, file)
}

func (client *Client) export(ctx context.Context, projectID string, file download.File) (content []byte, err error) {
	defer func() { err = redactCredential(err, client.config.APIKey) }()
	if err := file.Options.Validate(file.Format); err != nil {
		return nil, err
	}
	format, ok := download.LookupFormat(file.Format)
	if !ok {
		return nil, fmt.Errorf("unsupported export format")
	}
	if err := download.ValidateLanguages(file.Languages); err != nil {
		return nil, err
	}
	switch file.Layout {
	case download.Combined:
		if !format.Combined || !slices.Contains(file.Languages, file.SourceLanguage) {
			return nil, fmt.Errorf("invalid combined export selection")
		}
	case download.PerLanguage:
		if len(file.Languages) != 1 {
			return nil, fmt.Errorf("per_language export requires one language")
		}
	default:
		return nil, fmt.Errorf("unsupported export layout")
	}
	endpoint, err := client.endpoint("batch", projectID, "export", nil)
	if err != nil {
		return nil, err
	}
	payload := struct {
		Format         string   `json:"format"`
		Languages      []string `json:"languages"`
		SourceLanguage *string  `json:"sourceLanguage,omitempty"`
		IncludeEmpty   bool     `json:"includeEmptyTranslations"`
		*download.ExportOptions
	}{Format: file.Format, Languages: file.Languages,
		IncludeEmpty: file.IncludeEmpty, ExportOptions: file.Options.Canonical()}
	if file.Layout == download.Combined {
		payload.SourceLanguage = &file.SourceLanguage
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
	content, err = io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("read export response: %w", err)
	}
	return content, nil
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
