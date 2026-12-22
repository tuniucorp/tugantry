package videoobjects

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
)

type LocalStore struct{ root string }

func NewLocal(root string) (*LocalStore, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, errors.New("video object root is required")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(abs, 0o700); err != nil {
		return nil, err
	}
	return &LocalStore{root: abs}, nil
}

func (s *LocalStore) Put(ctx context.Context, key string, reader io.Reader, size int64, _ string) error {
	if size < 0 {
		return errors.New("invalid video object size")
	}
	path, err := s.path(key)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".upload-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	written, copyErr := io.CopyN(temporary, &contextReader{ctx: ctx, reader: reader}, size)
	if copyErr == nil {
		var extra [1]byte
		if count, readErr := reader.Read(extra[:]); count != 0 || (readErr != nil && !errors.Is(readErr, io.EOF)) {
			copyErr = errors.New("video object size mismatch")
		}
	}
	if closeErr := temporary.Close(); copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil || written != size {
		if copyErr != nil {
			return copyErr
		}
		return errors.New("video object size mismatch")
	}
	if err = os.Chmod(temporaryPath, 0o600); err != nil {
		return err
	}
	return os.Rename(temporaryPath, path)
}

func (s *LocalStore) Open(_ context.Context, key string, requested *ByteRange) (Object, error) {
	path, err := s.path(key)
	if err != nil {
		return Object{}, err
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return Object{}, ErrNotFound
	}
	if err != nil {
		return Object{}, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return Object{}, err
	}
	result := Object{Body: file, Size: info.Size(), TotalSize: info.Size(), ContentType: mime.TypeByExtension(filepath.Ext(path))}
	if requested == nil {
		return result, nil
	}
	if requested.Start < 0 || requested.End < requested.Start || requested.Start >= info.Size() {
		file.Close()
		return Object{}, errors.New("invalid video object range")
	}
	end := min(requested.End, info.Size()-1)
	if _, err = file.Seek(requested.Start, io.SeekStart); err != nil {
		file.Close()
		return Object{}, err
	}
	result.Body = struct {
		io.Reader
		io.Closer
	}{Reader: io.LimitReader(file, end-requested.Start+1), Closer: file}
	result.Size = end - requested.Start + 1
	result.Range = &ByteRange{Start: requested.Start, End: end}
	return result, nil
}

func (s *LocalStore) Delete(_ context.Context, key string) error {
	path, err := s.path(key)
	if err != nil {
		return err
	}
	err = os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s *LocalStore) path(key string) (string, error) {
	if key == "" || strings.Contains(key, "\\") || strings.HasPrefix(key, "/") {
		return "", errors.New("invalid video object key")
	}
	clean := filepath.Clean(filepath.FromSlash(key))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("invalid video object key")
	}
	path := filepath.Join(s.root, clean)
	relative, err := filepath.Rel(s.root, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("invalid video object key")
	}
	return path, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(buffer []byte) (int, error) {
	select {
	case <-r.ctx.Done():
		return 0, r.ctx.Err()
	default:
		return r.reader.Read(buffer)
	}
}
