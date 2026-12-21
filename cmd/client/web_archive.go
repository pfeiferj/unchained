package main

import (
	"archive/zip"
	"io"
	"log"
	"maps"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func (u *receiverUI) openBackup(dir, file string) (*os.File, os.FileInfo, error) {
	info, err := u.root.Lstat(dir)
	if err != nil || !info.IsDir() {
		return nil, nil, os.ErrNotExist
	}
	name := filepath.Join(dir, file)
	info, err = u.root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil, nil, os.ErrNotExist
	}
	f, err := u.root.Open(name)
	return f, info, err
}

func (u *receiverUI) archive(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	id := query.Get("id")
	files, _ := parseFiles(defaultFiles)
	name := id
	if query.Has("file") {
		file := query.Get("file")
		files = fileSet{file: true}
		name += "--" + file
	}
	inv := u.inventory(w, r, selection{Route: id, Files: files})
	if inv == nil {
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + ".zip"}))
	if r.Method == http.MethodHead {
		return
	}
	zw := zip.NewWriter(w)
	for _, path := range slices.Sorted(maps.Keys(inv.stamps)) {
		if err := u.writeEntry(zw, path, inv.stamps[path]); err != nil {
			// Never finalize an incomplete ZIP as a successful download.
			log.Printf("archive %q: %v", path, err)
			panic(http.ErrAbortHandler)
		}
	}
	if err := zw.Close(); err != nil {
		panic(http.ErrAbortHandler)
	}
}

func (u *receiverUI) writeEntry(zw *zip.Writer, path string, stamp fileStamp) error {
	dir, file, _ := strings.Cut(path, "/")
	f, info, err := u.openBackup(dir, file)
	if err != nil {
		return err
	}
	defer closeLogged(f)
	if stamp != (fileStamp{info.Size(), info.ModTime().UnixNano(), fileIdentity(info)}) {
		return os.ErrInvalid
	}
	// Camera streams and Zstandard logs are already compressed.
	entry, err := zw.CreateHeader(&zip.FileHeader{Name: path, Method: zip.Store, Modified: info.ModTime()})
	if err != nil {
		return err
	}
	_, err = io.CopyN(entry, f, stamp.size)
	return err
}
