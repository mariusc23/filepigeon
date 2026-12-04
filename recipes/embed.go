// Package recipes holds the recipes that filepigeon has built in. Each
// folder holds one recipe and its fixtures.
package recipes

import "embed"

//go:embed */recipe.yaml */test.yaml
var FS embed.FS
