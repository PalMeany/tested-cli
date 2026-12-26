// Package app holds build metadata.
package app

// Version is set at build time via -ldflags "-X .../internal/app.Version=v0.2.1".
var Version = "dev"

const (
	Name          = "tested"
	Repo          = "https://github.com/PalMeany/tested-cli"
	Site          = "https://tested.netkitty.dev"
	SchemaVersion = 1
	UserAgent     = "tested-cli (+https://github.com/PalMeany/tested-cli)"
)
