// Package app holds build metadata.
package app

// Version is set at build time via -ldflags "-X .../internal/app.Version=v0.1.0".
var Version = "dev"

const (
	Name          = "tested"
	Repo          = "https://github.com/PalMeany/tested-cli"
	SchemaVersion = 1
	UserAgent     = "tested-cli (+https://github.com/PalMeany/tested-cli)"
)
