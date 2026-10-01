package postgres

import (
	"context"
	"embed"
	"io/fs"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	pgmigrate "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/migrate"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// RunMigrations applies all pending domain migrations. log is optional
// (variadic so every existing call site keeps compiling unchanged) — when
// provided, each migration step is logged through it via LoggerAdapter
// instead of going nowhere (pgmigrate.Runner.Logger, like Config.Logger,
// only became externally implementable in pgcommon v1.2.0).
func RunMigrations(ctx context.Context, dsn string, log ...port.Logger) error {
	// fs.Sub on an embedded FS with a known directory path is infallible;
	// an error here would be a programming mistake caught at build time.
	sub, _ := fs.Sub(migrationsFS, "migrations")
	runner := &pgmigrate.Runner{FS: sub, DSN: dsn}
	if len(log) > 0 && log[0] != nil {
		runner.Logger = NewLoggerAdapter(log[0])
	}
	return runner.Up(ctx)
}
