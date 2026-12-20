package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	chunk       = 16 << 10
	requestFile = "send"
)

type header struct {
	Path string
	Size int64
	Hash []byte
}

func digest(f *os.File) ([]byte, error) {
	h := sha256.New()
	_, err := io.Copy(h, f)
	return h.Sum(nil), err
}

func (l *link) expect(want string) error {
	m, err := l.read()
	if err != nil {
		return err
	}
	if string(m) != want {
		return fmt.Errorf("expected %s from peer", want)
	}
	return nil
}

func (l *link) upload(c config) error {
	root, err := os.OpenRoot(c.dir)
	if err != nil {
		return err
	}
	defer closeLogged(root)
	cutoff := time.Now().Add(-c.age)
	err = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if l.ctx.Err() != nil {
			return l.ctx.Err()
		}
		if d.IsDir() {
			return skipLocked(root, path)
		}
		if !c.files[d.Name()] {
			return nil
		}
		return l.offerFile(root, path, d, cutoff)
	})
	if err != nil {
		return err
	}
	if err = l.write([]byte("done")); err != nil {
		return err
	}
	return l.expect("ok")
}

func skipLocked(root *os.Root, path string) error {
	entries, err := fs.ReadDir(root.FS(), path)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".lock") {
			return fs.SkipDir
		}
	}
	return nil
}

func (l *link) offerFile(root *os.Root, path string, d fs.DirEntry, cutoff time.Time) error {
	info, err := d.Info()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.ModTime().After(cutoff) || !utf8.ValidString(path) {
		return nil
	}
	name, err := filepath.Localize(path)
	if err != nil {
		return err
	}
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer closeLogged(f)
	return l.offerContents(f, path, info.Size())
}

func (l *link) offerContents(f *os.File, path string, size int64) error {
	hash, err := digest(f)
	if err != nil {
		return err
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	meta, err := json.Marshal(header{path, size, hash})
	if err != nil {
		return err
	}
	if err = l.write(meta); err != nil {
		return err
	}
	reply, err := l.read()
	if err != nil {
		return err
	}
	switch string(reply) {
	case "skip":
		return nil
	case requestFile:
		return l.sendFile(f, path, size)
	default:
		return fmt.Errorf("invalid reply for %q", path)
	}
}

func (l *link) sendFile(f *os.File, path string, size int64) error {
	buf := make([]byte, chunk)
	for left := size; left > 0; {
		n, err := io.ReadFull(f, buf[:min(left, chunk)])
		if err != nil {
			return err
		}
		if err = l.write(buf[:n]); err != nil {
			return err
		}
		left -= int64(n)
	}
	if err := l.expect("ok"); err != nil {
		return err
	}
	log.Printf("uploaded %q (%d bytes)", path, size)
	return nil
}

func matchesRoute(path, route string) bool {
	if route == "" {
		return true
	}
	dir, _, _ := strings.Cut(path, "/")
	segment, ok := strings.CutPrefix(dir, route+"--")
	return ok && segment != "" && strings.Trim(segment, "0123456789") == ""
}

func (l *link) receive(dir string, files fileSet, route string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer closeLogged(root)
	matched := false
	for {
		m, err := l.read()
		if err != nil {
			return err
		}
		if string(m) == "done" {
			return l.finishReceive(route != "" && !matched)
		}
		var h header
		if err = json.Unmarshal(m, &h); err != nil {
			return err
		}
		if !matchesRoute(h.Path, route) {
			err = l.write([]byte("skip"))
		} else {
			err = l.store(root, h, files)
			matched = matched || files[filepath.Base(h.Path)]
		}
		if err != nil {
			return fmt.Errorf("receive %q: %w", h.Path, err)
		}
	}
}

func (l *link) finishReceive(wait bool) error {
	if err := l.write([]byte("ok")); err != nil {
		return err
	}
	// Let the sender close after the final acknowledgement arrives.
	select {
	case <-l.ctx.Done():
	case <-time.After(5 * time.Second):
	}
	if wait {
		return errIdle
	}
	return nil
}

func alreadyStored(root *os.Root, name string, h header) (bool, error) {
	info, err := root.Lstat(name)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("not a regular file")
	}
	if info.Size() != h.Size {
		return false, nil
	}
	f, err := root.Open(name)
	if err != nil {
		return false, err
	}
	defer closeLogged(f)
	hash, err := digest(f)
	return bytes.Equal(hash, h.Hash), err
}

func (l *link) store(root *os.Root, h header, files fileSet) error {
	name, err := filepath.Localize(h.Path)
	if err != nil || name == "." || h.Size < 0 || len(h.Hash) != sha256.Size {
		return fmt.Errorf("invalid metadata")
	}
	if !files[filepath.Base(name)] {
		return l.write([]byte("skip"))
	}
	same, err := alreadyStored(root, name, h)
	if err != nil {
		return err
	}
	if same {
		return l.write([]byte("skip"))
	}
	return l.download(root, name, h)
}

func (l *link) download(root *os.Root, name string, h header) error {
	dir := filepath.Dir(name)
	if err := root.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(dir, ".sync-"+rand.Text())
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	err = l.writeContents(f, h)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = root.Rename(tmp, name)
	}
	if err != nil {
		if cleanupErr := root.Remove(tmp); cleanupErr != nil {
			log.Printf("remove temporary file: %v", cleanupErr)
		}
		return err
	}
	log.Printf("stored %q", h.Path)
	return l.write([]byte("ok"))
}

func (l *link) writeContents(f *os.File, h header) error {
	if err := l.write([]byte(requestFile)); err != nil {
		return err
	}
	hash := sha256.New()
	out := io.MultiWriter(f, hash)
	for left := h.Size; left > 0; {
		data, err := l.read()
		if err != nil {
			return err
		}
		if len(data) == 0 || len(data) > chunk || int64(len(data)) > left {
			return fmt.Errorf("invalid chunk size")
		}
		if _, err = out.Write(data); err != nil {
			return err
		}
		left -= int64(len(data))
	}
	if !bytes.Equal(hash.Sum(nil), h.Hash) {
		return fmt.Errorf("checksum mismatch")
	}
	return nil
}
