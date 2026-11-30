// Package profiles embeds the language profiles (profiles/<lang>/profile.toml and
// rules.md, D-135). They are part of the behaviour and are versioned with the
// code; config/schema parses them.
package profiles

import "embed"

// FS holds one directory per language.
//
//go:embed */profile.toml */rules.md
var FS embed.FS
