// Package lists embeds the regional ignore lists shipped with the bot.
//
// Each file in ebird/ is named after a region in lower case (us-il.txt for US-IL)
// and holds one eBird common name per line. Species on a list are not posted for
// subscriptions using that list (they're common enough locally that eBird's
// "notable" flag is noise). See CONTRIBUTING.md to add a region.
package lists

import "embed"

// EBird holds ebird/*.txt.
//
//go:embed ebird/*.txt
var EBird embed.FS
