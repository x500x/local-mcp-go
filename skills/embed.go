package skills

import "embed"

// BundledFS embeds default built-in skills shipped with the localmcp binary.
//
//go:embed localmcp-bootstrap/SKILL.md skydive/SKILL.md
var BundledFS embed.FS
