// Package onionmail embeds project resources that must ship inside the
// binaries, most notably the multilingual administrator guide.
package onionmail

import _ "embed"

// GuideMD holds guide.md: the administrator guide in all supported
// languages, separated by "\n----\n". Each section starts with a
// "<!-- lang: xx -->" marker.
//
//go:embed guide.md
var GuideMD string
