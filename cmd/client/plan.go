package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	newest = "newest"
	oldest = "oldest"
)

var priority = []string{"qlog.zst", "qcamera.ts", "rlog.zst", "fcamera.hevc", "ecamera.hevc", "dcamera.hevc"}

type selection struct {
	Route string
	Files fileSet
	Order string
}

func (s selection) validate() error {
	if !slices.Contains([]string{"", newest, oldest}, s.Order) {
		return fmt.Errorf("order must be newest or oldest")
	}
	if s.Route != "" && (strings.ContainsAny(s.Route, `/\|`) || strings.TrimSpace(s.Route) == "") {
		return fmt.Errorf("expected a local route ID without a path or device prefix")
	}
	if len(s.Files) == 0 || len(s.Files) > len(priority) {
		return fmt.Errorf("invalid file selection")
	}
	for name := range s.Files {
		if !slices.Contains(priority, name) {
			return fmt.Errorf("unknown file type %q", name)
		}
	}
	return nil
}

func (l *link) readSelection() (selection, error) {
	var s selection
	data, err := l.read()
	if err != nil {
		return s, err
	}
	if err = json.Unmarshal(data, &s); err != nil {
		return s, err
	}
	return s, s.validate()
}

type candidate struct {
	path, route string
	segment     uint64
	rank        int
}

func newCandidate(name string) candidate {
	dir, _, _ := strings.Cut(name, "/")
	c := candidate{path: name, route: dir, rank: slices.Index(priority, path.Base(name))}
	if sep := strings.LastIndex(dir, "--"); sep > 0 {
		if n, err := strconv.ParseUint(dir[sep+2:], 10, 64); err == nil {
			c.route = dir[:sep]
			c.segment = n
		}
	}
	return c
}

func plan(ctx context.Context, root *os.Root, allowed fileSet, s selection) ([]candidate, error) {
	var files []candidate
	err := fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			if name != "." && !matchesRoute(name, s.Route) {
				return fs.SkipDir
			}
			return skipLocked(root, name)
		}
		if s.includes(name, d, allowed) {
			files = append(files, newCandidate(name))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(files, func(a, b candidate) int {
		byRoute := cmp.Compare(a.route, b.route)
		if s.Order != oldest {
			byRoute = -byRoute
		}
		return cmp.Or(cmp.Compare(a.rank, b.rank), byRoute, cmp.Compare(a.segment, b.segment), cmp.Compare(a.path, b.path))
	})
	return files, nil
}

func (s selection) includes(name string, d fs.DirEntry, allowed fileSet) bool {
	return allowed[d.Name()] && s.Files[d.Name()] && d.Type().IsRegular() && utf8.ValidString(name) && matchesRoute(name, s.Route)
}
