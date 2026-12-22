package videoobjects

import (
	"context"
	"errors"
	"io"
)

var ErrNotFound = errors.New("video object not found")

type ByteRange struct {
	Start int64
	End   int64
}

type Object struct {
	Body        io.ReadCloser
	Size        int64
	TotalSize   int64
	ContentType string
	Range       *ByteRange
}

type Store interface {
	Put(context.Context, string, io.Reader, int64, string) error
	Open(context.Context, string, *ByteRange) (Object, error)
	Delete(context.Context, string) error
}
