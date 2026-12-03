package fileoutput

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MateeDevs/sentiary-tools/go/internal/download"
)

func testConfig(t *testing.T) download.Config {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return download.Config{Name: "sentiary.toml", Directory: directory}
}

func openStore(t *testing.T, config download.Config, selected []string, force bool) *Store {
	t.Helper()
	store, err := Open(config, selected, force)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return store
}

func TestCleanupRemovesOnlyOwnedObsoleteFiles(t *testing.T) {
	config := testConfig(t)
	store := openStore(t, config, nil, false)
	old := filepath.Join(config.Directory, "old.strings")
	other := filepath.Join(config.Directory, "handwritten.txt")
	if err := os.WriteFile(other, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := store.Commit([]download.DownloadedFile{{File: download.File{Output: "ios", Path: old}, Content: []byte("old")}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.Validate(nil); err != nil {
		t.Fatal(err)
	}
	if err := store.Commit(nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("obsolete output remains")
	}
	if data, err := os.ReadFile(other); err != nil || string(data) != "keep" {
		t.Fatal("unrelated file changed")
	}
}

func TestManualChangesBlockOverwriteAndRemoval(t *testing.T) {
	for _, remove := range []bool{false, true} {
		t.Run(map[bool]string{false: "overwrite", true: "removal"}[remove], func(t *testing.T) {
			config := testConfig(t)
			store := openStore(t, config, nil, false)
			file := download.File{Output: "ios", Path: filepath.Join(config.Directory, "catalog")}
			if err := store.Commit([]download.DownloadedFile{{File: file, Content: []byte("generated")}}, nil); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file.Path, []byte("edited"), 0o644); err != nil {
				t.Fatal(err)
			}
			files := []download.File{file}
			if remove {
				files = nil
			}
			if err := store.Validate(files); err == nil {
				t.Fatal("manual edit was not protected")
			}
		})
	}
}

func TestUntrackedDestinationsRequireForce(t *testing.T) {
	config := testConfig(t)
	file := download.File{Output: "ios", Path: filepath.Join(config.Directory, "catalog")}
	if err := os.WriteFile(file.Path, []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := openStore(t, config, nil, false)
	if err := store.Validate([]download.File{file}); err == nil {
		t.Fatal("untracked file was accepted")
	}
	store.force = true
	if err := store.Validate([]download.File{file}); err != nil {
		t.Fatal(err)
	}
}

func TestSelectedPullPreservesOtherOutputOwnership(t *testing.T) {
	config := testConfig(t)
	store := openStore(t, config, nil, false)
	ios := download.File{Output: "ios", Path: filepath.Join(config.Directory, "ios")}
	web := download.File{Output: "web", Path: filepath.Join(config.Directory, "web")}
	if err := store.Commit([]download.DownloadedFile{{File: ios, Content: []byte("ios")}, {File: web, Content: []byte("web")}}, nil); err != nil {
		t.Fatal(err)
	}
	store.selected = []string{"ios"}
	if err := store.Validate(nil); err != nil {
		t.Fatal(err)
	}
	if err := store.Commit(nil, nil); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(web.Path); err != nil || string(data) != "web" {
		t.Fatal("unselected output changed")
	}
	if len(store.previous["web"]) != 1 {
		t.Fatal("unselected ownership lost")
	}
}

func TestConcurrentPullWaitCanBeCancelled(t *testing.T) {
	config := testConfig(t)
	openStore(t, config, nil, false)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if other, err := OpenContext(ctx, config, nil, false); err == nil {
		other.Close()
		t.Fatal("concurrent pull acquired lock")
	}
}

func TestOutputCannotOverwriteConfiguration(t *testing.T) {
	config := testConfig(t)
	store := openStore(t, config, nil, true)
	if err := store.Validate([]download.File{{Path: filepath.Join(config.Directory, "sentiary.toml")}}); err == nil {
		t.Fatal("config overwrite accepted")
	}
}

func TestCaseOnlyPathChangeCannotDeleteTheReplacement(t *testing.T) {
	config := testConfig(t)
	store := openStore(t, config, nil, true)
	file := download.File{Output: "ios", Path: filepath.Join(config.Directory, "Catalog")}
	if err := store.Commit([]download.DownloadedFile{{File: file, Content: []byte("generated")}}, nil); err != nil {
		t.Fatal(err)
	}
	file.Path = filepath.Join(config.Directory, "catalog")
	if err := store.Validate([]download.File{file}); err == nil {
		t.Fatal("case-only relocation was accepted")
	}
}

func TestSymbolicLinkDestinationsAreRejectedEvenWithForce(t *testing.T) {
	config := testConfig(t)
	file := filepath.Join(config.Directory, "catalog")
	if err := os.Symlink(filepath.Join(config.Directory, "outside"), file); err != nil {
		t.Skip(err)
	}
	store := openStore(t, config, nil, true)
	if err := store.Validate([]download.File{{Path: file}}); err == nil {
		t.Fatal("symbolic link accepted")
	}
}

func TestCachePublicationFailureRestoresOutputsAndOwnership(t *testing.T) {
	cfg := testConfig(t)
	store := openStore(t, cfg, nil, false)
	file := func(name, content string) download.DownloadedFile {
		return download.DownloadedFile{File: download.File{Path: filepath.Join(cfg.Directory, name), Output: "mobile"}, Content: []byte(content)}
	}
	before := []download.DownloadedFile{file("old", "obsolete"), file("existing", "original")}
	if err := store.Commit(before, nil); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(store.path)
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New("cache disk full")
	after := []download.DownloadedFile{file("existing", "updated"), file("added", "new")}
	if err := store.Commit(after, func() error { return failure }); !errors.Is(err, failure) {
		t.Fatalf("expected cache publication failure, got %v", err)
	}
	for _, expected := range before {
		data, err := os.ReadFile(expected.Path)
		if err != nil || !bytes.Equal(data, expected.Content) {
			t.Fatalf("%s after rollback: %q, %v", expected.Path, data, err)
		}
	}
	if _, err := os.Stat(after[1].Path); !os.IsNotExist(err) {
		t.Fatalf("new output survived failed pull: %v", err)
	}
	restored, err := os.ReadFile(store.path)
	if err != nil || !bytes.Equal(original, restored) {
		t.Fatalf("ownership changed: %s, %v", restored, err)
	}
}

func TestRollbackFailureKeepsTheOriginalFileForRecovery(t *testing.T) {
	cfg := testConfig(t)
	store := openStore(t, cfg, nil, false)
	file := download.DownloadedFile{File: download.File{Path: filepath.Join(cfg.Directory, "translation"), Output: "mobile"}, Content: []byte("original")}
	if err := store.Commit([]download.DownloadedFile{file}, nil); err != nil {
		t.Fatal(err)
	}
	file.Content = []byte("updated")
	failure := errors.New("cache failure")
	err := store.Commit([]download.DownloadedFile{file}, func() error {
		if err := os.Remove(file.Path); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(file.Path, 0700); err != nil {
			t.Fatal(err)
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatalf("missing original failure: %v", err)
	}
	backups, globErr := filepath.Glob(filepath.Join(cfg.Directory, ".sentiary-backup-*"))
	if globErr != nil || len(backups) != 1 || !strings.Contains(err.Error(), backups[0]) {
		t.Fatalf("missing recovery path: %v, %v, %v", backups, globErr, err)
	}
	if data, err := os.ReadFile(backups[0]); err != nil || string(data) != "original" {
		t.Fatalf("backup lost: %q, %v", data, err)
	}
}

func TestOutputFailureDoesNotPublishSet(t *testing.T) {
	cfg := testConfig(t)
	store := openStore(t, cfg, nil, false)
	file := download.DownloadedFile{File: download.File{Path: filepath.Join(cfg.Directory, "file"), Output: "mobile"}, Content: []byte("original")}
	if err := store.Commit([]download.DownloadedFile{file}, nil); err != nil {
		t.Fatal(err)
	}
	conflict := download.DownloadedFile{File: download.File{Path: filepath.Join(cfg.Directory, "directory"), Output: "mobile"}, Content: []byte("unused")}
	if err := os.Mkdir(conflict.Path, 0700); err != nil {
		t.Fatal(err)
	}
	file.Content = []byte("updated")
	if err := store.Commit([]download.DownloadedFile{file, conflict}, func() error { t.Fatal("published failed output set"); return nil }); err == nil {
		t.Fatal("expected destination conflict")
	}
	if data, err := os.ReadFile(file.Path); err != nil || string(data) != "original" {
		t.Fatalf("earlier destination changed: %q, %v", data, err)
	}
}
