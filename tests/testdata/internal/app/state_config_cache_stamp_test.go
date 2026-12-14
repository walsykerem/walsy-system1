package app

import (
	"os"
	"path/filepath"
	"testing"
)

func configCacheTestHome(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	dir, err := stateDirPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	soConfigSnapMu.Lock()
	soConfigSnap = soConfigSnapshot{}
	soConfigSnapMu.Unlock()
	return filepath.Join(dir, "config.txt")
}

func configCacheIsEmpty(t *testing.T) {
	t.Helper()
	soConfigSnapMu.Lock()
	cached := soConfigSnap
	soConfigSnapMu.Unlock()
	if cached.info != nil {
		t.Fatal("snapshot published for a read that did not come from the stamped file")
	}
}

// The mode can change after the cache's Lstat and before the read. That error
// must not be pinned to the earlier 0600 stamp: restoring 0600 on the same
// inode must reread and recover.
func TestConfigCacheModeRaceRecovers(t *testing.T) {
	path := configCacheTestHome(t)
	want := "mode=advisory\n"
	if err := os.WriteFile(path, []byte(want), 0600); err != nil {
		t.Fatal(err)
	}

	orig := soConfigReader()
	setSOConfigReader(func(p string) ([]byte, os.FileInfo, error) {
		setSOConfigReader(orig)
		if err := os.Chmod(p, 0644); err != nil {
			t.Fatal(err)
		}
		return orig(p)
	})
	defer setSOConfigReader(orig)

	if _, err := loadSOConfigSnapshot(); err == nil {
		t.Fatal("want mode rejection")
	}
	configCacheIsEmpty(t)

	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := loadSOConfigSnapshot()
	if err != nil || string(got) != want {
		t.Fatalf("recovered read = %q, %v; want %q", got, err, want)
	}
}

// A cold miss seen between Lstat and read has no file handle. It must not be
// cached under an existing file's stamp: restoring that file must be reread.
func TestConfigCacheMissingPathRecovers(t *testing.T) {
	path := configCacheTestHome(t)
	want := "mode=enforcing\n"
	if err := os.WriteFile(path, []byte(want), 0600); err != nil {
		t.Fatal(err)
	}
	aside := path + ".aside"

	orig := soConfigReader()
	setSOConfigReader(func(p string) ([]byte, os.FileInfo, error) {
		setSOConfigReader(orig)
		if err := os.Rename(p, aside); err != nil {
			t.Fatal(err)
		}
		return orig(p)
	})
	defer setSOConfigReader(orig)

	got, err := loadSOConfigSnapshot()
	if err != nil || len(got) != 0 {
		t.Fatalf("missing read = %q, %v; want empty, nil", got, err)
	}
	configCacheIsEmpty(t)

	if err := os.Rename(aside, path); err != nil {
		t.Fatal(err)
	}
	got, err = loadSOConfigSnapshot()
	if err != nil || string(got) != want {
		t.Fatalf("restored read = %q, %v; want %q", got, err, want)
	}
}

// An in-place edit between Lstat and read keeps the inode but not the stamp;
// those bytes must not be published under the stamp that no longer describes them.
func TestConfigCacheEditedInPlaceNotPublished(t *testing.T) {
	path := configCacheTestHome(t)
	if err := os.WriteFile(path, []byte("old\n"), 0600); err != nil {
		t.Fatal(err)
	}

	orig := soConfigReader()
	setSOConfigReader(func(p string) ([]byte, os.FileInfo, error) {
		setSOConfigReader(orig)
		if err := os.WriteFile(p, []byte("new-and-longer\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return orig(p)
	})
	defer setSOConfigReader(orig)

	if _, err := loadSOConfigSnapshot(); err != nil {
		t.Fatal(err)
	}
	configCacheIsEmpty(t)
}

// An unsafe shape must drop an earlier success, so a later file that reuses
// the same stamp cannot be served from the cache.
func TestConfigCacheUnsafeShapeDropsEarlierSuccess(t *testing.T) {
	path := configCacheTestHome(t)
	if err := os.WriteFile(path, []byte("mode=advisory\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSOConfigSnapshot(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSOConfigSnapshot(); err == nil {
		t.Fatal("want mode rejection")
	}
	configCacheIsEmpty(t)
}

// A replacement between Lstat and read yields valid bytes from a different
// inode; those bytes must not be published under the old stamp.
func TestConfigCacheReplacedHandleNotPublished(t *testing.T) {
	path := configCacheTestHome(t)
	if err := os.WriteFile(path, []byte("old\n"), 0600); err != nil {
		t.Fatal(err)
	}

	orig := soConfigReader()
	setSOConfigReader(func(p string) ([]byte, os.FileInfo, error) {
		setSOConfigReader(orig)
		if err := os.Rename(p, p+".old"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("new\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return orig(p)
	})
	defer setSOConfigReader(orig)

	if _, err := loadSOConfigSnapshot(); err != nil {
		t.Fatal(err)
	}
	configCacheIsEmpty(t)
}
