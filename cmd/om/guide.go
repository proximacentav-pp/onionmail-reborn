package main

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	onionmail "onionmail"
)

var guideLangRe = regexp.MustCompile(`(?m)^<!--\s*lang:\s*([a-zA-Z-]+)\s*-->\s*$`)

// guideSections splits guide.md on the "\n----\n" separators and maps each
// "<!-- lang: xx -->" marker to its section text.
func guideSections() map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(onionmail.GuideMD, "\n----\n") {
		m := guideLangRe.FindStringSubmatch(part)
		if m == nil {
			continue
		}
		lang := strings.ToLower(m[1])
		text := strings.TrimSpace(part[len(m[0]):])
		if text != "" {
			out[lang] = text
		}
	}
	return out
}

func guideCmd(args []string) int {
	langs := guideSections()
	if len(langs) == 0 {
		fmt.Fprintln(os.Stderr, "om guide: no guide is embedded in this build")
		return 1
	}
	for _, a := range args {
		if a == "-h" || a == "--help" {
			fmt.Println("Usage: om guide [en|ru|de|fr|es]")
			return 0
		}
	}
	lang := "en"
	if len(args) > 0 {
		lang = strings.ToLower(strings.TrimSpace(args[0]))
	}
	// Accept a few common aliases.
	switch lang {
	case "english", "eng":
		lang = "en"
	case "russian", "rus":
		lang = "ru"
	case "german", "deutsch":
		lang = "de"
	case "french", "fra":
		lang = "fr"
	case "spanish", "español", "espanol":
		lang = "es"
	}
	text, ok := langs[lang]
	if !ok {
		available := make([]string, 0, len(langs))
		for l := range langs {
			available = append(available, l)
		}
		sort.Strings(available)
		fmt.Fprintf(os.Stderr, "om guide: no guide for %q; available: %s\n", lang, strings.Join(available, ", "))
		return 1
	}
	fmt.Println(text)
	return 0
}
