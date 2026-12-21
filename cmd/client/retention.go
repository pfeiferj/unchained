package main

import (
	"cmp"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
)

type backupFile struct {
	candidate
	size int64
}

func oldestFirst(a, b backupFile) int {
	return cmp.Or(cmp.Compare(a.route, b.route), cmp.Compare(a.segment, b.segment), cmp.Compare(a.path, b.path))
}

type storageLimit struct {
	limit, used int64
	files       []backupFile
}

func scanStorage(root *os.Root, limit int64) (*storageLimit, error) {
	if limit == 0 {
		return nil, nil
	}
	s := &storageLimit{limit: limit}
	// Include earlier backups even if the receiver's selection has changed.
	supported, err := parseFiles(defaultFiles)
	if err != nil {
		return nil, err
	}
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || !supported[d.Name()] || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		s.files = append(s.files, backupFile{newCandidate(name), info.Size()})
		s.used += info.Size()
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(s.files, oldestFirst)
	return s, s.prune(root)
}

// Repeated scans offer evicted files again. Only accept an offer if it
// can fit without evicting anything newer, accounting for replacements.
func (s *storageLimit) accepts(name string, size int64) bool {
	if s == nil {
		return true
	}
	if size > s.limit {
		return false
	}
	incoming := backupFile{newCandidate(name), size}
	free := s.limit - s.used
	for _, f := range s.files {
		if free >= size || oldestFirst(f, incoming) > 0 {
			break
		}
		free += f.size
	}
	return free >= size
}

func (s *storageLimit) stored(root *os.Root, name string, size int64) error {
	if s == nil {
		return nil
	}
	f := backupFile{newCandidate(name), size}
	i, found := slices.BinarySearchFunc(s.files, f, oldestFirst)
	if found {
		s.used -= s.files[i].size
		s.files[i] = f
	} else {
		s.files = slices.Insert(s.files, i, f)
	}
	s.used += size
	return s.prune(root)
}

func (s *storageLimit) prune(root *os.Root) error {
	for s.used > s.limit {
		f := s.files[0]
		if err := root.Remove(filepath.FromSlash(f.path)); err != nil {
			return err
		}
		log.Printf("deleted %q (storage limit)", f.path)
		s.files = s.files[1:]
		s.used -= f.size
	}
	return nil
}
