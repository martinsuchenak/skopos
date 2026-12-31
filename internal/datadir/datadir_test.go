package datadir

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolve(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows
	t.Setenv("XDG_DATA_HOME", "")
	data := filepath.Join(home, ".local", "share", "skopos")

	check := func(name, database, index, wantDB, wantIndex string) {
		t.Helper()
		db, idx, err := Resolve(database, index)
		if err != nil || db != wantDB || idx != wantIndex {
			t.Errorf("%s: got %q, %q, %v; want %q, %q", name, db, idx, err, wantDB, wantIndex)
		}
	}

	// A configured path is used as it is, and the indexes stay where they
	// were for such a server.
	t.Chdir(t.TempDir())
	check("configured database", "/srv/x.db", "", "/srv/x.db", localIndexDir)
	check("both configured", "x.db", "idx", "x.db", "idx")
	if _, err := os.Stat(data); !os.IsNotExist(err) {
		t.Errorf("a configured path must not create the data folder: %v", err)
	}

	// Nothing configured: the same place from any directory.
	for range 2 {
		t.Chdir(t.TempDir())
		check("default", "", "", filepath.Join(data, "skopos.db"), filepath.Join(data, "indexes"))
	}
	check("index configured", "", "idx", filepath.Join(data, "skopos.db"), "idx")
	if info, err := os.Stat(data); err != nil || !info.IsDir() {
		t.Errorf("the data folder is created: %v", err)
	}

	// A database from before the data folder keeps being used, with its indexes.
	if err := os.WriteFile("skopos.db", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	check("existing ./skopos.db", "", "", "skopos.db", localIndexDir)

	t.Chdir(t.TempDir())
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdg)
	check("XDG_DATA_HOME", "", "", filepath.Join(xdg, "skopos", "skopos.db"), filepath.Join(xdg, "skopos", "indexes"))
}
