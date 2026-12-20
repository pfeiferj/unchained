package main

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

type checksumCache struct {
	db   *sql.DB
	root string
}

func cachePath(dir string, send bool) (string, error) {
	if onComma() {
		path := filepath.Join(commaStateDir, "checksums.db")
		if err := migrateLegacyFile(path, "/data/media/0/unchained.db"); err != nil {
			return "", err
		}
		return path, nil
	}
	if !send {
		return filepath.Join(dir, ".unchained.db"), nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "unchained", "checksums.db"), nil
}

func (c *config) initCache(name string, send bool) error {
	if name == "" {
		return nil
	}
	auto := name == "auto"
	var err error
	if auto {
		name, err = cachePath(c.dir, send)
	}
	if err == nil {
		c.cache, err = openCache(name, c.dir)
	}
	if err != nil && auto {
		return fmt.Errorf("checksum cache unavailable: %w", err)
	}
	return err
}

func openCache(name, dir string) (*checksumCache, error) {
	base, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", name)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`PRAGMA busy_timeout=2000;
 CREATE TABLE IF NOT EXISTS checksums (
 path TEXT PRIMARY KEY, size INTEGER NOT NULL, modified INTEGER NOT NULL,
 identity TEXT NOT NULL, digest BLOB NOT NULL, cached INTEGER NOT NULL);
 DELETE FROM checksums WHERE cached < unixepoch()-2592000;`)
	if err != nil {
		closeLogged(db)
		return nil, err
	}
	return &checksumCache{db, base}, nil
}

func (c *checksumCache) lookup(name string, info os.FileInfo) []byte {
	if c == nil {
		return nil
	}
	var sum []byte
	err := c.db.QueryRow(`SELECT digest FROM checksums WHERE path=? AND size=? AND modified=? AND identity=?`, filepath.Join(c.root, name), info.Size(), info.ModTime().UnixNano(), fileIdentity(info)).Scan(&sum)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		log.Printf("cache lookup: %v", err)
	}
	if len(sum) != sha256.Size {
		return nil
	}
	return sum
}

func (c *checksumCache) remember(name string, info os.FileInfo, sum []byte) {
	if c == nil {
		return
	}
	_, err := c.db.Exec(`INSERT OR REPLACE INTO checksums VALUES(?,?,?,?,?,?)`, filepath.Join(c.root, name), info.Size(), info.ModTime().UnixNano(), fileIdentity(info), sum, time.Now().Unix())
	if err != nil {
		log.Printf("cache write: %v", err)
	}
}

func (c *checksumCache) checksum(f *os.File, name string, info os.FileInfo) ([]byte, error) {
	if sum := c.lookup(name, info); sum != nil {
		return sum, nil
	}
	sum, err := digest(f)
	if err != nil {
		return nil, err
	}
	after, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) || fileIdentity(after) != fileIdentity(info) {
		return nil, fmt.Errorf("file changed while hashing %q", name)
	}
	c.remember(name, info, sum)
	return sum, nil
}
