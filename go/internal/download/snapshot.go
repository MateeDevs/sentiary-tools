package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// State records the project metadata observed at the start of a pull.
type State struct {
	TermsLastModified *time.Time `json:"termsLastModified"`
	Languages         []string   `json:"languages"`
}

type SnapshotRepository interface {
	Repository
	ExportFiles(context.Context, Project, map[string]File) (map[string][]byte, error)
	Server() string
	State(context.Context, Project) (State, error)
}

// Request excludes credentials, aliases, and output paths.
type Request struct {
	ProjectID      string
	Format         string
	Layout         Layout
	Languages      []string
	SourceLanguage string
	IncludeMissing bool
	Options        *ExportOptions `json:",omitempty"`
}

func RequestFor(config Config, file File) Request {
	return Request{ProjectID: config.Projects[file.Project].ID, Format: file.Format, Layout: file.Layout,
		Languages: slices.Sorted(slices.Values(file.Languages)), SourceLanguage: file.SourceLanguage, IncludeMissing: file.IncludeMissing,
		Options: file.Options.Canonical()}
}
func Digest(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }
func (r Request) ID() string    { data, _ := json.Marshal(r); return Digest(data) }

type CachedExport struct {
	Request  Request
	Checksum string
	Content  []byte `json:"-"`
	Valid    bool   `json:"-"`
}

const SnapshotVersion = 3

type Snapshot struct {
	Version     int
	Selection   string
	CompletedAt time.Time
	Projects    map[string]State
	Exports     map[string]CachedExport
}

// SnapshotCache reads and publishes complete sets under short process locks.
type SnapshotCache interface {
	Read() ([]Snapshot, error)
	Publish(Snapshot) error
}

type statePlanner struct{ states map[string]State }

func (p statePlanner) Languages(_ context.Context, project Project) ([]string, error) {
	return p.states[project.ID].Languages, nil
}

func selectedConfig(config Config, selected []string) (Config, error) {
	copy := config
	copy.Outputs = map[string]Output{}
	if len(selected) == 0 {
		return config, nil
	}
	for _, name := range selected {
		output, ok := config.Outputs[name]
		if !ok {
			return Config{}, fmt.Errorf("unknown output %q", name)
		}
		if _, duplicate := copy.Outputs[name]; duplicate {
			return Config{}, fmt.Errorf("duplicate output selection")
		}
		copy.Outputs[name] = output
	}
	return copy, nil
}

func selectionID(config Config) string {
	var requests []string
	for _, output := range config.Outputs {
		languages := output.Languages
		if output.AllLanguages {
			languages = []string{"*"}
		}
		source := output.SourceLanguage
		if output.Layout == PerLanguage {
			source = ""
		}
		requests = append(requests, (Request{ProjectID: config.Projects[output.Project].ID, Format: output.Format, Layout: output.Layout,
			Languages: slices.Sorted(slices.Values(languages)), SourceLanguage: source, IncludeMissing: output.IncludeMissing,
			Options: output.Options.Canonical()}).ID())
	}
	slices.Sort(requests)
	data, _ := json.Marshal(slices.Compact(requests))
	return Digest(data)
}

// FetchSnapshot authenticates selected projects before reusing local export bytes.
func FetchSnapshot(ctx context.Context, config Config, selected []string, repository SnapshotRepository, cache SnapshotCache) ([]DownloadedFile, error) {
	config, err := selectedConfig(config, selected)
	if err != nil {
		return nil, err
	}
	previous, err := cache.Read()
	if err != nil {
		return nil, err
	}

	snapshot := Snapshot{
		Version:   SnapshotVersion,
		Selection: selectionID(config),
		Projects:  map[string]State{},
		Exports:   map[string]CachedExport{},
	}
	checked := map[Project]bool{}
	for _, output := range config.Outputs {
		project := config.Projects[output.Project]
		if checked[project] {
			continue
		}
		state, err := repository.State(ctx, project)
		if err != nil {
			return nil, fmt.Errorf("read project batch info: %w", err)
		}
		checked[project] = true
		snapshot.Projects[project.ID] = state
	}

	files, err := Plan(ctx, config, nil, statePlanner{snapshot.Projects})
	if err != nil {
		return nil, err
	}
	type batch struct {
		project Project
		files   map[string]File
	}
	missing := map[string]batch{}
	seen := map[string]bool{}
	for _, file := range files {
		project := config.Projects[file.Project]
		request := RequestFor(config, file)
		id := request.ID()
		if seen[id] {
			continue
		}
		seen[id] = true
		cached, found := findExport(previous, project.ID, snapshot.Projects[project.ID].TermsLastModified, id)
		if found {
			snapshot.Exports[id] = cached
			continue
		}
		group, exists := missing[project.ID]
		if !exists {
			group = batch{project: project, files: map[string]File{}}
			missing[project.ID] = group
		}
		group.files[id] = file
	}
	for _, group := range missing {
		contents, err := repository.ExportFiles(ctx, group.project, group.files)
		if err != nil {
			return nil, err
		}
		for id, file := range group.files {
			content, ok := contents[id]
			if !ok {
				return nil, fmt.Errorf("missing export for output %q", file.Output)
			}
			snapshot.Exports[id] = CachedExport{Request: RequestFor(config, file), Checksum: Digest(content), Content: content, Valid: true}
		}
	}
	downloaded, err := restoreFiles(config, files, snapshot)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	snapshot.CompletedAt = time.Now().UTC()
	if err := cache.Publish(snapshot); err != nil {
		return nil, fmt.Errorf("publish download set: %w", err)
	}
	return downloaded, nil
}

func findExport(snapshots []Snapshot, projectID string, modified *time.Time, key string) (CachedExport, bool) {
	if modified == nil {
		return CachedExport{}, false
	}
	for _, snapshot := range snapshots {
		previous := snapshot.Projects[projectID].TermsLastModified
		if snapshot.Version != SnapshotVersion || previous == nil || !previous.Equal(*modified) {
			continue
		}
		export, ok := snapshot.Exports[key]
		if ok && export.Valid && export.Checksum == Digest(export.Content) {
			return export, true
		}
	}
	return CachedExport{}, false
}

// RestoreSnapshot uses exactly one completed set, including its language expansion.
func RestoreSnapshot(ctx context.Context, config Config, selected []string, cache SnapshotCache) ([]DownloadedFile, time.Time, error) {
	config, err := selectedConfig(config, selected)
	if err != nil {
		return nil, time.Time{}, err
	}
	snapshots, err := cache.Read()
	if err != nil {
		return nil, time.Time{}, err
	}
	for _, snapshot := range snapshots {
		covered := true
		for _, output := range config.Outputs {
			if _, ok := snapshot.Projects[config.Projects[output.Project].ID]; !ok {
				covered = false
			}
		}
		if !covered {
			continue
		}
		files, err := Plan(ctx, config, nil, statePlanner{snapshot.Projects})
		if err != nil {
			return nil, time.Time{}, err
		}
		for _, file := range files {
			if _, ok := snapshot.Exports[RequestFor(config, file).ID()]; !ok {
				covered = false
			}
		}
		if !covered {
			continue
		}
		restored, err := restoreFiles(config, files, snapshot)
		return restored, snapshot.CompletedAt, err
	}
	return nil, time.Time{}, fmt.Errorf("no completed download set covers the requested exports")
}
func restoreFiles(config Config, files []File, snapshot Snapshot) ([]DownloadedFile, error) {
	result := make([]DownloadedFile, 0, len(files))
	for _, file := range files {
		export, ok := snapshot.Exports[RequestFor(config, file).ID()]
		if !ok || !export.Valid || export.Checksum != Digest(export.Content) {
			return nil, fmt.Errorf("cached export is missing or corrupt; run an online pull")
		}
		result = append(result, DownloadedFile{file, export.Content})
	}
	return result, nil
}
