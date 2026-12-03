package configfile

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/MateeDevs/sentiary-tools/go/internal/download"
)

const validConfig = `config_version = 1
[projects.app]
id = "project"
api_key = "project-secret"
languages = ["en", "cs"]
source_language = "en"
include_missing = true
[outputs.ios]
project = "app"
format = "xcstrings"
layout = "combined"
path = "generated/Localizable.xcstrings"
`

func environment(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func userEnvironment(key string) func(string) string {
	return environment(map[string]string{"SENTIARY_USER_API_KEY": key})
}

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sentiary.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOutputInheritsProjectSettings(t *testing.T) {
	config, err := Load(writeConfig(t, validConfig), "", userEnvironment(""))
	if err != nil {
		t.Fatal(err)
	}
	output := config.Outputs["ios"]
	if !reflect.DeepEqual(output.Languages, []string{"en", "cs"}) || !output.IncludeMissing || output.SourceLanguage != "en" {
		t.Fatalf("incorrect inherited output: %+v", output)
	}
}

func TestDocumentedExamplePlansAndroidComposeAndOneCatalog(t *testing.T) {
	config, err := Load("../../examples/sentiary.toml", ".", userEnvironment(""))
	if err != nil {
		t.Fatal(err)
	}
	files, err := download.Plan(context.Background(), config, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 5 {
		t.Fatalf("expected two Android files, two Compose files, and one catalog; got %d", len(files))
	}
	catalog := files[len(files)-1]
	if catalog.Output != "ios" || catalog.Layout != download.Combined || !reflect.DeepEqual(catalog.Languages, []string{"cs", "en"}) {
		t.Fatalf("incorrect catalog plan: %+v", catalog)
	}
}

func TestExplicitOutputSettingsReplaceDefaults(t *testing.T) {
	config, err := Load(writeConfig(t, validConfig+`languages = ["cs"]
source_language = "cs"
include_missing = false
`), "", userEnvironment(""))
	if err != nil {
		t.Fatal(err)
	}
	output := config.Outputs["ios"]
	if !reflect.DeepEqual(output.Languages, []string{"cs"}) || output.IncludeMissing || output.SourceLanguage != "cs" {
		t.Fatalf("incorrect overridden output: %+v", output)
	}
}

func TestCredentialsPrecedence(t *testing.T) {
	for _, test := range []struct{ name, environment, local, expected string }{
		{"project", "", "", "project-secret"},
		{"local", "", "personal-secret", "project-secret"},
		{"environment", "environment-secret", "personal-secret", "project-secret"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := writeConfig(t, validConfig)
			if test.local != "" {
				if err := os.WriteFile(filepath.Join(filepath.Dir(path), "sentiary.local.toml"), []byte(`user_api_key = "`+test.local+`"`), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			config, err := Load(path, "", userEnvironment(test.environment))
			if err != nil {
				t.Fatal(err)
			}
			if config.Projects["app"].APIKey != test.expected {
				t.Fatal("incorrect credential precedence")
			}
		})
	}
}

func TestLocalSupplementCannotChangeOutputs(t *testing.T) {
	for _, test := range []struct{ name, content string }{
		{"populated table", "[outputs.other]\npath = 'other'"},
		{"empty table", "[outputs.other]\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := writeConfig(t, validConfig)
			if err := os.WriteFile(filepath.Join(filepath.Dir(path), "sentiary.local.toml"), []byte(test.content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(path, "", userEnvironment("")); err == nil {
				t.Fatal("accepted local output overrides")
			}
		})
	}
}

func TestInvalidConfigurations(t *testing.T) {
	for _, test := range []struct{ name, content string }{
		{"empty languages", strings.Replace(validConfig, `["en", "cs"]`, `[]`, 1)},
		{"missing languages", strings.Replace(validConfig, `languages = ["en", "cs"]`, "", 1)},
		{"duplicates", strings.Replace(validConfig, `["en", "cs"]`, `["en", "en"]`, 1)},
		{"missing source", strings.Replace(validConfig, `source_language = "en"`, "", 1)},
		{"unsupported combined format", strings.Replace(validConfig, `format = "xcstrings"`, `format = "android"`, 1)},
		{"combined path expression", strings.Replace(validConfig, `generated/Localizable`, `generated/{language}/Localizable`, 1)},
		{"combined map", validConfig + "[outputs.ios.locale_map]\nen = 'en'\n"},
		{"combined empty map", validConfig + "[outputs.ios.locale_map]\n"},
		{"empty source override", validConfig + "source_language = ''\n"},
		{"unknown property", validConfig + "unknown = true\n"},
		{"unknown version", strings.Replace(validConfig, "config_version = 1", "config_version = 2", 1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := Load(writeConfig(t, test.content), "", userEnvironment("")); err == nil {
				t.Fatal("invalid config accepted")
			}
		})
	}
}

func TestDecodeErrorsDoNotRevealSecrets(t *testing.T) {
	_, err := Load(writeConfig(t, strings.Replace(validConfig, `api_key = "project-secret"`, `api_key = ["private-secret"]`, 1)), "", userEnvironment(""))
	if err == nil || strings.Contains(err.Error(), "private-secret") {
		t.Fatalf("unsafe decode error: %v", err)
	}
}

func TestDiscoveryUsesNearestParentAndExplicitOverride(t *testing.T) {
	path := writeConfig(t, validConfig)
	child := filepath.Join(filepath.Dir(path), "child", "nested")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	config, err := Load("", child, userEnvironment(""))
	if err != nil {
		t.Fatal(err)
	}
	expected, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if config.Directory != expected {
		t.Fatalf("wrong config directory: %q", config.Directory)
	}
	if err := os.WriteFile(filepath.Join(child, "sentiary.toml"), []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load("", child, userEnvironment("")); err == nil {
		t.Fatal("ignored nearest config")
	}
	if _, err := Load(path, child, userEnvironment("")); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateLegacyIncludeEmpty(t *testing.T) {
	const output = "\n[outputs.ios]\nproject = 'app'\nformat = 'json'\npath = 'include_empty'\ninclude_empty = false\n"
	for _, test := range []struct{ name, project string }{
		{"table", "[projects.app]\nFIELD = true # include_empty\nid = 'include_empty'\nlanguages = ['en']"},
		{"dotted", "projects.app.'FIELD' = true\nprojects.app.id = 'include_empty'\nprojects.app.languages = ['en']"},
		{"inline", "projects = { app = { FIELD = true, id = 'include_empty', languages = ['en'] } }"},
	} {
		t.Run(test.name, func(t *testing.T) {
			template := strings.ReplaceAll("config_version = 1\n"+test.project+output, "\n", "\r\n")
			data := strings.Replace(template, "FIELD", "include_empty", 1)
			path := writeConfig(t, data)
			cfg, err := LoadForPull(path, "", nil, true, true)
			if err != nil || cfg.Outputs["ios"].IncludeMissing {
				t.Fatalf("unexpected preview: %v", err)
			}
			before, err := os.ReadFile(path)
			if err != nil || string(before) != data {
				t.Fatal("preview edited config")
			}
			if _, err := LoadOffline(path, ""); err != nil {
				t.Fatal(err)
			}
			want := strings.Replace(template, "FIELD", "include_missing", 1)
			want = strings.Replace(want, "include_empty = false", "include_missing = false", 1)
			after, err := os.ReadFile(path)
			if err != nil || string(after) != want {
				t.Fatal("migration changed unrelated bytes or missed a setting")
			}
		})
	}
}

func TestMigrationRejectsConflictingKeysWithoutEditing(t *testing.T) {
	data := strings.Replace(validConfig, "include_missing = true", "include_empty = false\ninclude_missing = true", 1)
	path := writeConfig(t, data)
	if _, err := LoadOffline(path, ""); err == nil {
		t.Fatal("accepted conflicting settings")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != data {
		t.Fatal("modified ambiguous config")
	}
}
