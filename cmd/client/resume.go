package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"os"
)

type resumeRequest struct {
	Offset int64
	Prefix []byte
}

func openPartial(root *os.Root, name string) (*os.File, error) {
	info, err := root.Lstat(name)
	if os.IsNotExist(err) {
		return root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("invalid partial file %q", name)
	}
	return root.OpenFile(name, os.O_RDWR, 0)
}

func (l *link) sendRequested(f *os.File, path string, size int64, reply []byte) error {
	var req resumeRequest
	if err := json.Unmarshal(reply, &req); err != nil {
		return err
	}
	offset, err := verifiedOffset(f, size, req)
	if err != nil {
		return err
	}
	if _, err = f.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	if err = l.write(fmt.Append(nil, offset)); err != nil {
		return err
	}
	return l.sendFile(f, path, size, offset)
}

func verifiedOffset(f io.Reader, size int64, req resumeRequest) (int64, error) {
	if req.Offset < 0 || req.Offset > size || len(req.Prefix) != sha256.Size {
		return 0, fmt.Errorf("invalid resume request")
	}
	h := sha256.New()
	if _, err := io.CopyN(h, f, req.Offset); err != nil {
		return 0, err
	}
	if !bytes.Equal(h.Sum(nil), req.Prefix) {
		return 0, nil
	}
	return req.Offset, nil
}

func (l *link) requestOffset(f *os.File, size int64, h hash.Hash) (int64, error) {
	n, err := io.Copy(h, io.LimitReader(f, size))
	if err != nil {
		return 0, err
	}
	request, err := json.Marshal(resumeRequest{Offset: n, Prefix: h.Sum(nil)})
	if err != nil {
		return 0, err
	}
	if err = l.write(request); err != nil {
		return 0, err
	}
	reply, err := l.read()
	if err != nil {
		return 0, err
	}
	var offset int64
	if json.Unmarshal(reply, &offset) != nil || (offset != 0 && offset != n) {
		return 0, fmt.Errorf("invalid resume response")
	}
	if offset == 0 {
		h.Reset()
	}
	if err = f.Truncate(offset); err != nil {
		return 0, err
	}
	_, err = f.Seek(offset, io.SeekStart)
	return offset, err
}
