package download

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

type memoryCache struct {
	sets []Snapshot
	fail bool
}

func (c *memoryCache) Read() ([]Snapshot, error) { return c.sets, nil }
func (c *memoryCache) Publish(s Snapshot) error {
	if c.fail {
		return errors.New("disk full")
	}
	c.sets = append([]Snapshot{s}, c.sets...)
	return nil
}

type snapshotRepo struct {
	state      State
	calls      int
	states     int
	stateError error
	export     func(File) ([]byte, error)
}

func (r *snapshotRepo) Server() string { return "https://example.test" }
func (r *snapshotRepo) State(context.Context, Project) (State, error) {
	r.states++
	return r.state, r.stateError
}
func (r *snapshotRepo) Languages(context.Context, Project) ([]string, error) {
	panic("pull should use batch info for languages")
}
func (r *snapshotRepo) ExportFiles(ctx context.Context, project Project, files map[string]File) (map[string][]byte, error) {
	contents := map[string][]byte{}
	for id, file := range files {
		data, err := r.Export(ctx, project, file)
		if err != nil {
			return nil, err
		}
		contents[id] = data
	}
	return contents, nil
}

func (r *snapshotRepo) Export(_ context.Context, _ Project, file File) ([]byte, error) {
	r.calls++
	if r.export != nil {
		return r.export(file)
	}
	return []byte{0, 255, 1}, nil
}
func newSnapshotRepo() *snapshotRepo {
	modified := time.Date(2026, 1, 1, 0, 0, 0, 123456000, time.UTC)
	return &snapshotRepo{state: State{TermsLastModified: &modified, Languages: []string{"en", "cs"}}}
}

func TestEditDuringExportRefreshesOnNextPull(t *testing.T) {
	repo := newSnapshotRepo()
	cache := &memoryCache{}
	cfg := config()
	out := cfg.Outputs["ios"]
	out.AllLanguages = true
	out.Languages = nil
	cfg.Outputs["ios"] = out
	original := *repo.state.TermsLastModified
	repo.export = func(File) ([]byte, error) {
		changed := original.Add(time.Microsecond)
		repo.state.TermsLastModified = &changed
		repo.state.Languages = []string{"en", "cs", "de"}
		return []byte("export"), nil
	}
	if _, err := FetchSnapshot(context.Background(), cfg, nil, repo, cache); err != nil {
		t.Fatal(err)
	}
	if repo.states != 1 || repo.calls != 1 || !cache.sets[0].Projects["p"].TermsLastModified.Equal(original) {
		t.Fatal("pull did not keep its starting timestamp")
	}
	files, err := FetchSnapshot(context.Background(), cfg, nil, repo, cache)
	if err != nil {
		t.Fatal(err)
	}
	if repo.states != 2 || repo.calls != 2 || len(files[0].Languages) != 3 {
		t.Fatalf("edit was missed on next pull: %+v", files)
	}
}

func TestMissingTimestampAlwaysDownloads(t *testing.T) {
	cache := &memoryCache{}
	repo := newSnapshotRepo()
	repo.state.TermsLastModified = nil
	for range 2 {
		if _, err := FetchSnapshot(context.Background(), config(), nil, repo, cache); err != nil {
			t.Fatal(err)
		}
	}
	if repo.calls != 2 {
		t.Fatal("missing timestamp reused an export")
	}
}

func TestCorruptOnlineObjectIsDownloadedAgain(t *testing.T) {
	cache := &memoryCache{}
	repo := newSnapshotRepo()
	ctx := context.Background()
	if _, err := FetchSnapshot(ctx, config(), nil, repo, cache); err != nil {
		t.Fatal(err)
	}
	for key, export := range cache.sets[0].Exports {
		export.Content = []byte("corrupt")
		cache.sets[0].Exports[key] = export
	}
	if _, err := FetchSnapshot(ctx, config(), nil, repo, cache); err != nil {
		t.Fatal(err)
	}
	if repo.calls != 2 {
		t.Fatal("corrupt cached bytes were used")
	}
}

func TestChangedSelectionDownloadsOnlyTheMissingExport(t *testing.T) {
	cache := &memoryCache{}
	repo := newSnapshotRepo()
	cfg := config()
	second := cfg.Outputs["ios"]
	second.Format = "json"
	second.Layout = PerLanguage
	second.Path = "{language}.json"
	second.Languages = []string{"en"}
	cfg.Outputs["android"] = second
	if _, err := FetchSnapshot(context.Background(), cfg, nil, repo, cache); err != nil {
		t.Fatal(err)
	}
	second.Options.Contexts = []string{"new-selection"}
	cfg.Outputs["android"] = second
	repo.calls = 0
	if _, err := FetchSnapshot(context.Background(), cfg, nil, repo, cache); err != nil {
		t.Fatal(err)
	}
	if repo.calls != 1 {
		t.Fatalf("expected one new export request, got %d", repo.calls)
	}
}

func TestOfflineSubsetIgnoresNamesPathsAndCredentials(t *testing.T) {
	cache := &memoryCache{}
	repo := newSnapshotRepo()
	cfg := config()
	other := cfg.Outputs["ios"]
	other.Format = "json"
	other.Layout = PerLanguage
	other.Path = "{language}.json"
	cfg.Outputs["android"] = other
	if _, err := FetchSnapshot(context.Background(), cfg, nil, repo, cache); err != nil {
		t.Fatal(err)
	}
	moved := config()
	out := moved.Outputs["ios"]
	out.Path = "/other-checkout/build/catalog"
	moved.Outputs = map[string]Output{"renamed": out}
	moved.Projects["app"] = Project{ID: "p"}
	files, completed, err := RestoreSnapshot(context.Background(), moved, nil, cache)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Path != out.Path || completed.IsZero() {
		t.Fatalf("wrong restoration: %+v", files)
	}
}
func TestOfflineDoesNotCombineSets(t *testing.T) {
	cache := &memoryCache{}
	repo := newSnapshotRepo()
	cfg := config()
	out := cfg.Outputs["ios"]
	out.Format = "json"
	out.Layout = PerLanguage
	out.Path = "{language}.json"
	cfg.Outputs["android"] = out
	for _, name := range []string{"ios", "android"} {
		if _, err := FetchSnapshot(context.Background(), cfg, []string{name}, repo, cache); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := RestoreSnapshot(context.Background(), cfg, nil, cache); err == nil {
		t.Fatal("combined independent sets")
	}
}
func TestOfflineRejectsNewestCorruptCoveringSet(t *testing.T) {
	cache := &memoryCache{}
	repo := newSnapshotRepo()
	ctx := context.Background()
	if _, err := FetchSnapshot(ctx, config(), nil, repo, cache); err != nil {
		t.Fatal(err)
	}
	for key, export := range cache.sets[0].Exports {
		export.Valid = false
		cache.sets[0].Exports[key] = export
	}
	if files, _, err := RestoreSnapshot(ctx, config(), nil, cache); err == nil || files != nil {
		t.Fatal("restored corrupt files")
	}
}
func TestCacheFailureReturnsNoFilesAndPreservesPreviousSet(t *testing.T) {
	cache := &memoryCache{}
	repo := newSnapshotRepo()
	ctx := context.Background()
	if _, err := FetchSnapshot(ctx, config(), nil, repo, cache); err != nil {
		t.Fatal(err)
	}
	previous := cache.sets[0].CompletedAt
	cache.fail = true
	files, err := FetchSnapshot(ctx, config(), nil, repo, cache)
	if err == nil || files != nil || !cache.sets[0].CompletedAt.Equal(previous) {
		t.Fatal("failed cache publication changed set")
	}
}
func TestOnlineFailureDoesNotUseCompletedSet(t *testing.T) {
	cache := &memoryCache{}
	repo := newSnapshotRepo()
	ctx := context.Background()
	if _, err := FetchSnapshot(ctx, config(), nil, repo, cache); err != nil {
		t.Fatal(err)
	}
	repo.stateError = errors.New("unauthorized")
	if _, err := FetchSnapshot(ctx, config(), nil, repo, cache); err == nil {
		t.Fatal("fell back offline")
	}
}
func TestOfflineWildcardUsesStoredLanguageList(t *testing.T) {
	cache := &memoryCache{}
	repo := newSnapshotRepo()
	cfg := config()
	out := cfg.Outputs["ios"]
	out.AllLanguages = true
	out.Languages = nil
	cfg.Outputs["ios"] = out
	if _, err := FetchSnapshot(context.Background(), cfg, nil, repo, cache); err != nil {
		t.Fatal(err)
	}
	cache.sets[0].CompletedAt = time.Now().Add(-365 * 24 * time.Hour)
	files, _, err := RestoreSnapshot(context.Background(), cfg, nil, cache)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(files[0].Languages, []string{"cs", "en"}) {
		t.Fatal("wrong stored languages")
	}
}

func TestPartialDownloadCannotPublishAnySet(t *testing.T) {
	cache := &memoryCache{}
	repo := newSnapshotRepo()
	cfg := config()
	out := cfg.Outputs["ios"]
	out.Format = "json"
	out.Layout = PerLanguage
	out.Path = "{language}.json"
	cfg.Outputs["ios"] = out
	repo.export = func(File) ([]byte, error) {
		if repo.calls == 2 {
			return nil, errors.New("connection lost")
		}
		return []byte("first"), nil
	}
	files, err := FetchSnapshot(context.Background(), cfg, nil, repo, cache)
	if err == nil || files != nil || len(cache.sets) != 0 {
		t.Fatal("partial download escaped as completed set")
	}
}
