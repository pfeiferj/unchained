package main

import (
	"bytes"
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
)

const (
	chunk         = 16 << 10
	partialSuffix = ".partial"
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
	req, err := l.readSelection()
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(c.dir)
	if err != nil {
		return err
	}
	defer closeLogged(root)
	l.limit(c.bandwidth, req.Limit)
	s := req.permitted(c)
	cutoff := time.Now().Add(-c.age)
	if req.List || s.Route != "" {
		return l.routeScan(root, s, cutoff, req.List)
	}
	if err = l.offerPlan(root, s, cutoff); err != nil {
		return err
	}
	return l.endScan(complete)
}

func (l *link) routeScan(root *os.Root, s selection, cutoff time.Time, list bool) error {
	before, err := s.scan(l.ctx, root, cutoff)
	if err != nil {
		return err
	}
	if list {
		return l.sendRoutes(before, s.Order)
	}
	if err = l.offerPlan(root, s, cutoff); err != nil {
		return err
	}
	after, err := s.scan(l.ctx, root, cutoff)
	if err != nil {
		return err
	}
	status := routeStatus(before[s.Route], after[s.Route])
	if status == complete && l.progress.synced+l.progress.skipped != after[s.Route].Files {
		status = changed
	}
	return l.endScan(status)
}

func (l *link) offerPlan(root *os.Root, s selection, cutoff time.Time) error {
	files, err := plan(l.ctx, root, s.Files, s)
	if err != nil {
		return err
	}
	for _, file := range files {
		if err = l.offerFile(root, file.path, cutoff); err != nil {
			return err
		}
	}
	l.progress.summary()
	return nil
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

func (l *link) offerFile(root *os.Root, path string, cutoff time.Time) error {
	if err := l.ctx.Err(); err != nil {
		return err
	}
	name, err := filepath.Localize(path)
	if err != nil {
		return err
	}
	info, err := root.Lstat(name)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.ModTime().After(cutoff) {
		return nil
	}
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer closeLogged(f)
	return l.offerContents(f, path, info)
}

func (l *link) offerContents(f *os.File, path string, info os.FileInfo) error {
	size := info.Size()
	hash, err := l.cache.checksum(f, path, info)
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
	if string(reply) == "skip" {
		l.progress.skipped++
		return nil
	}
	return l.sendRequested(f, path, size, reply)
}

func (l *link) sendFile(f *os.File, path string, size, offset int64) error {
	block := chunk
	if l.limiter != nil {
		block = l.limiter.Burst()
	}
	buf := make([]byte, block)
	for left := size - offset; left > 0; {
		n, err := io.ReadFull(f, buf[:min(left, int64(block))])
		if err != nil {
			return err
		}
		if err = l.sendChunk(buf[:n]); err != nil {
			return err
		}
		left -= int64(n)
		l.progress.report(path, n, size, left)
	}
	if err := l.expect("ok"); err != nil {
		return err
	}
	l.progress.synced++
	log.Printf("uploaded %q (%d bytes, resumed at %d)", path, size-offset, offset)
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

func (l *link) receive(c config) error {
	if job := c.requests.take(); job != nil {
		l.job = job
		defer c.requests.finish(job)
		c.route, c.files = job.route, fileSet{job.file: true}
	}
	request, err := json.Marshal(syncRequest{selection{c.route, c.files, c.order}, c.list, c.bandwidth})
	if err != nil {
		return err
	}
	if err = l.write(request); err != nil {
		return err
	}
	if c.list {
		return l.receiveRoutes(c.output)
	}
	root, err := os.OpenRoot(c.dir)
	if err != nil {
		return err
	}
	defer closeLogged(root)
	l.storage, err = scanStorage(root, int64(c.maxStorage))
	if err != nil {
		return err
	}
	err = l.receiveOffers(root, c.files, c.route)
	if err == nil && l.job == nil && c.requests != nil {
		c.requests.mu.Lock()
		c.requests.lastScan = time.Now()
		c.requests.mu.Unlock()
	}
	return err
}

func (l *link) receiveOffers(root *os.Root, files fileSet, route string) error {
	matched := false
	for {
		m, err := l.read()
		if err != nil {
			return err
		}
		switch string(m) {
		case complete, pending, missing, unavailable, changed:
			l.progress.summary()
			return l.finishStatus(route, string(m), matched)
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

func (l *link) alreadyStored(root *os.Root, name string, h header) (bool, error) {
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
	hash, err := l.cache.checksum(f, name, info)
	return bytes.Equal(hash, h.Hash), err
}

func (l *link) acceptOffer(h header) bool {
	ok := l.storage.accepts(h.Path, h.Size)
	if !ok && l.job != nil {
		l.job.blocked = true
	}
	return ok
}

func (l *link) store(root *os.Root, h header, files fileSet) error {
	name, err := filepath.Localize(h.Path)
	if err != nil || name == "." || h.Size < 0 || len(h.Hash) != sha256.Size {
		return fmt.Errorf("invalid metadata")
	}
	if !files[filepath.Base(name)] {
		l.progress.skipped++
		return l.write([]byte("skip"))
	}
	same, err := l.alreadyStored(root, name, h)
	if err != nil {
		return err
	}
	if same || !l.acceptOffer(h) {
		l.progress.skipped++
		return l.write([]byte("skip"))
	}
	return l.download(root, name, h)
}

func (l *link) download(root *os.Root, name string, h header) error {
	dir := filepath.Dir(name)
	if err := root.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := name + partialSuffix
	f, err := openPartial(root, tmp)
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
		return err
	}
	if info, statErr := root.Lstat(name); statErr == nil {
		l.cache.remember(name, info, h.Hash)
	}
	if err := l.storage.stored(root, h.Path, h.Size); err != nil {
		return err
	}
	l.progress.synced++
	log.Printf("stored %q", h.Path)
	return l.write([]byte("ok"))
}

func (l *link) writeContents(f *os.File, h header) error {
	hash := sha256.New()
	offset, err := l.requestOffset(f, h.Size, hash)
	if err != nil {
		return err
	}
	out := io.MultiWriter(f, hash)
	for left := h.Size - offset; left > 0; {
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
		l.progress.report(h.Path, len(data), h.Size, left)
	}
	if !bytes.Equal(hash.Sum(nil), h.Hash) {
		return fmt.Errorf("checksum mismatch")
	}
	return nil
}
