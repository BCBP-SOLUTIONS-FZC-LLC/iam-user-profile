package postgres

import (
	"context"
	"embed"
	"io/fs"

	pgmigrate "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/pkg/migrate"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// RunMigrations applies all pending domain migrations.
func RunMigrations(ctx context.Context, dsn string) error {
	// fs.Sub on an embedded FS with a known directory path is infallible;
	// an error here would be a programming mistake caught at build time.
	sub, _ := fs.Sub(migrationsFS, "migrations")
	return (&pgmigrate.Runner{FS: sub, DSN: dsn}).Up(ctx)
}
