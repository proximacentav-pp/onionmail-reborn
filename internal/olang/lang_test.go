package olang

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadMergesExtraOverrides(t *testing.T) {
	dir := t.TempDir()
	main := `{
		"languages": ["en", "ru"],
		"om": {"Save": {"ru": "Сохранить"}},
		"front": {"ru": {"Spam": "Спам"}}
	}`
	if err := os.WriteFile(filepath.Join(dir, "languages.json"), []byte(main), 0o600); err != nil {
		t.Fatal(err)
	}
	extra := `{
		"front": {
			"ru": {"Spam": "Спам (новое)", "OK": "ОК"},
			"de": {"OK": "OK"}
		},
		"language_names": {"de": "Deutsch"}
	}`
	if err := os.WriteFile(filepath.Join(dir, "languages.extra.json"), []byte(extra), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := Load(filepath.Join(dir, "languages.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Overrides replace existing values per language...
	if got := b.FrontText("ru", "Spam"); got != "Спам (новое)" {
		t.Fatalf("Spam/ru = %q, want override", got)
	}
	// ...add new keys...
	if got := b.FrontText("ru", "OK"); got != "ОК" {
		t.Fatalf("OK/ru = %q, want ОК", got)
	}
	// ...and add new languages next to the existing ones.
	if !b.HasLang("de") {
		t.Fatal("de was not added to languages")
	}
	if got := b.FrontText("de", "OK"); got != "OK" {
		t.Fatalf("OK/de = %q, want OK", got)
	}
	if got := b.OmText("ru", "Save"); got != "Сохранить" {
		t.Fatalf("Save/ru = %q, base value lost", got)
	}
	if b.LanguageNames["de"] != "Deutsch" {
		t.Fatalf("language_names/de = %q", b.LanguageNames["de"])
	}
}

func TestLoadWithoutExtraFile(t *testing.T) {
	dir := t.TempDir()
	main := `{"front": {"ru": {"Spam": "Спам"}}}`
	if err := os.WriteFile(filepath.Join(dir, "languages.json"), []byte(main), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := Load(filepath.Join(dir, "languages.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := b.FrontText("ru", "Spam"); got != "Спам" {
		t.Fatalf("Spam/ru = %q, want Спам", got)
	}
	if got := b.FrontText("ru", "Missing"); got != "Missing" {
		t.Fatalf("missing key fallback = %q", got)
	}
}

func TestLoadInvalidExtraFileIgnored(t *testing.T) {
	dir := t.TempDir()
	main := `{"front": {"ru": {"Spam": "Спам"}}}`
	if err := os.WriteFile(filepath.Join(dir, "languages.json"), []byte(main), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "languages.extra.json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := Load(filepath.Join(dir, "languages.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := b.FrontText("ru", "Spam"); got != "Спам" {
		t.Fatalf("Spam/ru = %q, broken extra must be ignored", got)
	}
}
