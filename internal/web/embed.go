// Package web embeds all browser-facing assets so the binary is self-contained.
package web

import "embed"

//go:embed templates/*.html assets/*
var FS embed.FS
