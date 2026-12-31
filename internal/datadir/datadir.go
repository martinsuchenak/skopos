// Package datadir decides where the server keeps its database and code
// indexes when nobody said: one fixed folder of the user, so `skopos serve`
// finds the same data from whichever directory it is started in.
package datadir

import (
	"fmt"
	"os"
	"path/filepath"
)

const (
	dbFile = "skopos.db"
	// localIndexDir is the per-repo index of the local-only CLI, and where
	// the server kept its indexes when it ran next to its database.
	localIndexDir = ".skopos/indexes"
)

// Dir returns the user's skopos data folder: $XDG_DATA_HOME/skopos, else
// ~/.local/share/skopos on every platform (as the config is in
// ~/.config/skopos). "" when there is no home directory.
func Dir() string {
	if x := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(x) {
		return filepath.Join(x, "skopos")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".local", "share", "skopos")
}

// Resolve returns the database path and index directory to use for the
// configured values ("" = not configured).
//
//   - A configured value is used as it is.
//   - Without a database path, a skopos.db in the current directory is still
//     used (the default before there was a data folder); otherwise the
//     database is in Dir, which is created.
//   - Without an index directory, the indexes follow the database: in Dir
//     with it, else .skopos/indexes in the current directory.
func Resolve(database, indexDir string) (string, string, error) {
	inDir := false
	dir := Dir()
	if database == "" {
		database = dbFile
		if _, err := os.Stat(dbFile); err != nil && dir != "" {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return "", "", fmt.Errorf("creating the data folder (set --database-path for another place): %w", err)
			}
			database, inDir = filepath.Join(dir, dbFile), true
		}
	}
	if indexDir == "" {
		indexDir = localIndexDir
		if inDir {
			indexDir = filepath.Join(dir, "indexes")
		}
	}
	return database, indexDir, nil
}
