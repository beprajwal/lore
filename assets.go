// Package loreassets embeds the portable agent interface in the standalone binary.
package loreassets

import "embed"

// Files contains canonical skills and native-command templates.
//
//go:embed skills/lore/SKILL.md commands/lore/*.md
var Files embed.FS
