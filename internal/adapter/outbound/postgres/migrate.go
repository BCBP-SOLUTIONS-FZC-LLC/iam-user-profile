package postgres

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"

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
	var logger port.Logger
	if len(log) > 0 && log[0] != nil {
		logger = log[0]
		runner.Logger = NewLoggerAdapter(logger)
	}
	err := runner.Up(ctx)
	if !errors.Is(err, pgmigrate.ErrVersionNotInSource) {
		return err
	}
	// The database records a version this image has no migration for. When
	// it is NEWER than every migration embedded here — a rollback
	// (helm rollback / --atomic) to an image older than the last applied
	// migration — keep running on the newer schema rather than crash-loop the
	// rollback: migrations here follow expand/contract (additive first,
	// destructive changes only once no running image needs the old shape),
	// so the previous image works against the next schema. A foreign or
	// dirty version, or one this image should know, still fails startup.
	recorded, dirty, verr := runner.Version(ctx)
	latest, lerr := latestEmbeddedVersion(sub)
	if verr != nil && !errors.Is(verr, pgmigrate.ErrVersionNotInSource) || lerr != nil || dirty || recorded <= latest {
		return err
	}
	if logger != nil {
		logger.Warn("database schema is newer than this image's migrations — continuing (rollback); migrations must stay backward compatible (expand/contract)",
			map[string]interface{}{"recorded_version": recorded, "latest_embedded_version": latest})
	}
	return nil
}

// latestEmbeddedVersion returns the highest NNNNNN_ prefix in the embedded
// migrations.
func latestEmbeddedVersion(sub fs.FS) (uint, error) {
	entries, err := fs.ReadDir(sub, ".")
	if err != nil {
		return 0, err
	}
	var latest uint
	for _, e := range entries {
		prefix, _, ok := strings.Cut(e.Name(), "_")
		if !ok {
			continue
		}
		v, err := strconv.ParseUint(prefix, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("migration %s: %w", e.Name(), err)
		}
		if uint(v) > latest {
			latest = uint(v)
		}
	}
	return latest, nil
}
