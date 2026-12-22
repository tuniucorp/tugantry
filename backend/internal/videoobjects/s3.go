package videoobjects

import (
	"context"
	"errors"
	"io"

	"tugantry/backend/internal/objectstore"
)

type S3Config struct {
	Endpoint, Region, Bucket, Prefix string
	AccessKey, SecretKey             string
	PathStyle                        bool
}

type S3Store struct {
	inner *objectstore.S3Store
}

func NewS3(ctx context.Context, input S3Config) (*S3Store, error) {
	store, err := objectstore.NewS3(ctx, objectstore.S3Config{
		Endpoint:             input.Endpoint,
		Region:               input.Region,
		Bucket:               input.Bucket,
		Prefix:               input.Prefix,
		AccessKey:            input.AccessKey,
		SecretKey:            input.SecretKey,
		PathStyle:            input.PathStyle,
		ServerSideEncryption: true,
	})
	if err != nil {
		return nil, err
	}
	return &S3Store{inner: store}, nil
}

func (s *S3Store) Put(ctx context.Context, key string, reader io.Reader, size int64, contentType string) error {
	return s.inner.Put(ctx, key, reader, size, contentType)
}

func (s *S3Store) Open(ctx context.Context, key string, requested *ByteRange) (Object, error) {
	var br *objectstore.ByteRange
	if requested != nil {
		br = &objectstore.ByteRange{Start: requested.Start, End: requested.End}
	}
	obj, err := s.inner.Open(ctx, key, br)
	if err != nil {
		if errors.Is(err, objectstore.ErrNotFound) {
			return Object{}, ErrNotFound
		}
		return Object{}, err
	}
	var outRange *ByteRange
	if obj.Range != nil {
		outRange = &ByteRange{Start: obj.Range.Start, End: obj.Range.End}
	}
	return Object{
		Body:        obj.Body,
		Size:        obj.Size,
		TotalSize:   obj.TotalSize,
		ContentType: obj.ContentType,
		Range:       outRange,
	}, nil
}

func (s *S3Store) Delete(ctx context.Context, key string) error {
	return s.inner.Delete(ctx, key)
}
