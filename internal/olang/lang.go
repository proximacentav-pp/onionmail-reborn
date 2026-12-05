package olang

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type Bundle struct {
	Languages     []string                     `json:"languages"`
	LanguageNames map[string]string            `json:"language_names"`
	Om            map[string]map[string]string `json:"om"`
	Front         map[string]map[string]string `json:"front"`
	Vendor        map[string]map[string]string `json:"vendor"`
	VendorDynamic map[string][]string          `json:"vendor_dynamic"`
}

func Load(path string) (*Bundle, error) {
	if path == "" {
		path = findLangFile()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var b Bundle
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, err
	}
	if len(b.Languages) == 0 {
		b.Languages = []string{"en", "de", "fr", "ru", "es"}
	}
	// Small translation fixes ship as a separate override file next to the
	// main one, so the big file does not have to be rewritten for a few
	// strings (languages.json -> languages.extra.json).
	b.mergeExtra(extraPath(path))
	return &b, nil
}

// extraPath is the optional override file belonging to the main language
// file: same path with ".json" replaced by ".extra.json".
func extraPath(path string) string {
	return strings.TrimSuffix(path, ".json") + ".extra.json"
}

// mergeExtra applies the optional ".extra.json" overrides: per (key, lang)
// a non-empty override replaces the base value, unknown keys and languages
// are added. A missing or invalid override file is ignored.
func (b *Bundle) mergeExtra(path string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var e Bundle
	if err := json.Unmarshal(raw, &e); err != nil {
		return
	}
	// Languages appearing in the overrides become available too, even
	// without an explicit "languages" entry.
	for _, m := range []map[string]map[string]string{e.Om, e.Front, e.Vendor} {
		for l := range m {
			if !b.HasLang(l) {
				b.Languages = append(b.Languages, l)
			}
		}
	}
	for _, l := range e.Languages {
		if !b.HasLang(l) {
			b.Languages = append(b.Languages, l)
		}
	}
	if b.LanguageNames == nil {
		b.LanguageNames = map[string]string{}
	}
	for k, v := range e.LanguageNames {
		b.LanguageNames[k] = v
	}
	b.Om = mergeSection(b.Om, e.Om)
	b.Front = mergeSection(b.Front, e.Front)
	b.Vendor = mergeSection(b.Vendor, e.Vendor)
	if len(e.VendorDynamic) > 0 {
		if b.VendorDynamic == nil {
			b.VendorDynamic = map[string][]string{}
		}
		for k, v := range e.VendorDynamic {
			b.VendorDynamic[k] = v
		}
	}
}

func mergeSection(base, extra map[string]map[string]string) map[string]map[string]string {
	if len(extra) == 0 {
		return base
	}
	if base == nil {
		base = map[string]map[string]string{}
	}
	for k, m := range extra {
		if base[k] == nil {
			base[k] = map[string]string{}
		}
		for lang, v := range m {
			if v != "" {
				base[k][lang] = v
			}
		}
	}
	return base
}

func findLangFile() string {
	candidates := []string{}
	if v := os.Getenv("ONIONMAIL_LANG_FILE"); v != "" {
		candidates = append(candidates, v)
	}
	candidates = append(candidates,
		"/usr/local/share/onionmail/languages.json",
		"languages.json",
	)
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "languages.json"),
			filepath.Join(dir, "..", "share", "onionmail", "languages.json"),
		)
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return "languages.json"
}

func (b *Bundle) HasLang(lang string) bool {
	for _, l := range b.Languages {
		if l == lang {
			return true
		}
	}
	return false
}

func (b *Bundle) OmText(lang, key string) string {
	if m, ok := b.Om[key]; ok {
		if v, ok := m[lang]; ok && v != "" {
			return v
		}
	}
	return key
}

func (b *Bundle) FrontText(lang, key string) string {
	if m, ok := b.Front[lang]; ok {
		if v, ok := m[key]; ok {
			return v
		}
	}
	return key
}

func (b *Bundle) FrontFormat(lang, key string, args map[string]string) string {
	text := b.FrontText(lang, key)
	return Format(text, args)
}

func Format(text string, args map[string]string) string {
	if len(args) == 0 {
		return text
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	for _, k := range keys {
		text = strings.ReplaceAll(text, "{"+k+"}", args[k])
	}
	return text
}
