//go:build identityfixture

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"strings"

	"github.com/google/uuid"
)

type localArchive struct{ directory string }

// Put commits create-only evidence; the local generation identifies its bytes.
func (a localArchive) Put(ctx context.Context, name string, content []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if name == "" || len(name) > 1024 || path.IsAbs(name) || path.Clean(name) != name || strings.Contains(name, "..") || strings.ContainsAny(name, "\\\r\n\x00") || !strings.HasSuffix(name, ".yaml") || len(content) == 0 || len(content) > 16384 {
		return "", errors.New("invalid local archive revision")
	}
	root, err := os.OpenRoot(a.directory)
	if err != nil {
		return "", err
	}
	defer root.Close()
	directory := path.Dir(name)
	if err = root.MkdirAll(directory, 0700); err != nil {
		return "", err
	}
	for current := directory; current != "."; current = path.Dir(current) {
		info, e := root.Lstat(current)
		if e != nil || !info.IsDir() {
			return "", errors.New("archive directory is not private storage")
		}
	}
	pending := path.Join(directory, ".pending-"+uuid.NewString())
	file, err := root.OpenFile(pending, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	defer root.Remove(pending)
	if _, err = file.Write(content); err == nil {
		err = file.Sync()
	}
	if err == nil {
		err = file.Chmod(0440)
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	if err = root.Link(pending, name); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	retained, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer retained.Close()
	info, err := retained.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0222 != 0 {
		return "", errors.New("archive revision is not immutable")
	}
	raw, err := io.ReadAll(io.LimitReader(retained, 16385))
	if err != nil || !bytes.Equal(raw, content) {
		return "", errors.New("immutable archive revision conflicts")
	}
	parent, err := root.Open(directory)
	if err != nil {
		return "", err
	}
	err = parent.Sync()
	closeErr = parent.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
