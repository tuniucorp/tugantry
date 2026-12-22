// Package objectstore provides a general-purpose S3-compatible object storage
// client for TuGantry. It works with Alibaba Cloud OSS (S3 endpoint),
// Volcengine TOS, AWS S3, MinIO, Ceph RGW, and other S3-compatible stores
// without vendor-specific SDK coupling.
package objectstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

var ErrNotFound = errors.New("object not found")

// ByteRange represents an inclusive HTTP byte range [Start, End].
type ByteRange struct {
	Start int64
	End   int64
}

// Object represents a readable stream retrieved from object storage.
type Object struct {
	Body        io.ReadCloser
	Size        int64
	TotalSize   int64
	ContentType string
	Range       *ByteRange
}

// Store defines the minimal object storage contract used by TuGantry.
type Store interface {
	Put(ctx context.Context, key string, reader io.Reader, size int64, contentType string) error
	Open(ctx context.Context, key string, requested *ByteRange) (Object, error)
	Delete(ctx context.Context, key string) error
}

// S3Config configures a generic S3/OSS-compatible object store.
type S3Config struct {
	Endpoint             string
	Region               string
	Bucket               string
	Prefix               string
	AccessKey            string
	SecretKey            string
	PathStyle            bool
	AllowInsecureHTTP    bool
	ServerSideEncryption bool
	AutoCreateBucket     bool
}

// S3Store implements Store backed by any S3-compatible endpoint (Alibaba Cloud
// OSS, AWS S3, Volcengine TOS, MinIO, Ceph RGW, etc.).
type S3Store struct {
	client           *s3.Client
	bucket           string
	prefix           string
	sse              bool
	autoCreateBucket bool
	bucketReadyMu    sync.Mutex
	bucketReady      bool
}

func newHTTPClient() *awshttp.BuildableClient {
	return awshttp.NewBuildableClient().
		WithDialerOptions(func(d *net.Dialer) {
			d.Timeout = 5 * time.Second
			d.KeepAlive = 30 * time.Second
		}).
		WithTransportOptions(func(tr *http.Transport) {
			tr.MaxIdleConns = 128
			tr.MaxIdleConnsPerHost = 64
			tr.IdleConnTimeout = 90 * time.Second
			tr.ResponseHeaderTimeout = 30 * time.Second
			tr.DisableCompression = true
		})
}

// NewS3 validates config and constructs an S3-compatible object store client.
func NewS3(ctx context.Context, cfg S3Config) (*S3Store, error) {
	cfg.Endpoint = strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	cfg.Region = strings.TrimSpace(cfg.Region)
	cfg.Bucket = strings.TrimSpace(cfg.Bucket)
	cfg.Prefix = strings.Trim(strings.TrimSpace(cfg.Prefix), "/")
	cfg.AccessKey = strings.TrimSpace(cfg.AccessKey)
	cfg.SecretKey = strings.TrimSpace(cfg.SecretKey)

	parsed, err := url.Parse(cfg.Endpoint)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("invalid object storage endpoint")
	}
	if parsed.Scheme != "https" && !(cfg.AllowInsecureHTTP && parsed.Scheme == "http") {
		return nil, errors.New("object storage endpoint must use https")
	}
	if cfg.Region == "" || cfg.Bucket == "" || cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, errors.New("incomplete object storage credentials or bucket")
	}
	if cfg.Prefix != "" {
		if _, err := SanitizeKey(cfg.Prefix); err != nil {
			return nil, fmt.Errorf("invalid object storage prefix: %w", err)
		}
	}

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion(cfg.Region),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.SecretKey, "")),
		awsconfig.WithHTTPClient(newHTTPClient()),
	)
	if err != nil {
		return nil, err
	}
	client := s3.NewFromConfig(awsCfg, func(opts *s3.Options) {
		opts.BaseEndpoint = aws.String(cfg.Endpoint)
		opts.UsePathStyle = cfg.PathStyle
	})
	return &S3Store{
		client:           client,
		bucket:           cfg.Bucket,
		prefix:           cfg.Prefix,
		sse:              cfg.ServerSideEncryption,
		autoCreateBucket: cfg.AutoCreateBucket,
	}, nil
}

// Client returns the underlying AWS SDK v2 S3 client.
func (s *S3Store) Client() *s3.Client { return s.client }

// Prefix returns the normalized key prefix configured for this store.
func (s *S3Store) Prefix() string { return s.prefix }

// EnsureBucket verifies the configured bucket exists and creates it when
// AutoCreateBucket is enabled (intended for local MinIO/S3 development).
func (s *S3Store) EnsureBucket(ctx context.Context) error {
	if !s.autoCreateBucket {
		return nil
	}
	s.bucketReadyMu.Lock()
	defer s.bucketReadyMu.Unlock()
	if s.bucketReady {
		return nil
	}
	if _, err := s.client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(s.bucket)}); err == nil {
		s.bucketReady = true
		return nil
	}
	if _, err := s.client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(s.bucket)}); err != nil {
		if _, headErr := s.client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(s.bucket)}); headErr != nil {
			return fmt.Errorf("create object storage bucket %q: %w", s.bucket, err)
		}
	}
	s.bucketReady = true
	return nil
}

// SanitizeKey validates a relative object key and rejects path traversal or
// control characters.
func SanitizeKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "" || len(key) > 512 || strings.HasPrefix(key, "/") || strings.Contains(key, "\\") {
		return "", errors.New("invalid object key")
	}
	for _, r := range key {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("object key contains control characters")
		}
	}
	parts := strings.Split(key, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", errors.New("object key contains invalid path segment")
		}
	}
	cleaned := path.Clean(key)
	if cleaned == "." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", errors.New("invalid object key")
	}
	return cleaned, nil
}

// OwnerScopedKey deterministically namespaces an artifact key by a SHA-256
// digest of owner so storage paths never leak raw user identifiers and cannot
// collide across owners.
func OwnerScopedKey(owner, taskID, artifactID string) (string, error) {
	owner = strings.TrimSpace(owner)
	taskID = strings.TrimSpace(taskID)
	artifactID = strings.TrimSpace(artifactID)
	if owner == "" || taskID == "" || artifactID == "" {
		return "", errors.New("owner, taskID, and artifactID are required")
	}
	if _, err := SanitizeKey(taskID); err != nil || strings.Contains(taskID, "/") {
		return "", errors.New("invalid taskID")
	}
	if _, err := SanitizeKey(artifactID); err != nil || strings.Contains(artifactID, "/") {
		return "", errors.New("invalid artifactID")
	}
	sum := sha256.Sum256([]byte(owner))
	return fmt.Sprintf("artifacts/%s/%s/%s", hex.EncodeToString(sum[:16]), taskID, artifactID), nil
}

func (s *S3Store) fullKey(key string) (string, error) {
	clean, err := SanitizeKey(key)
	if err != nil {
		return "", err
	}
	if s.prefix == "" {
		return clean, nil
	}
	return s.prefix + "/" + clean, nil
}

func (s *S3Store) Put(ctx context.Context, key string, reader io.Reader, size int64, contentType string) error {
	if size < 0 {
		return errors.New("invalid object size")
	}
	if s.autoCreateBucket {
		if err := s.EnsureBucket(ctx); err != nil {
			return err
		}
	}
	fk, err := s.fullKey(key)
	if err != nil {
		return err
	}
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/octet-stream"
	}
	input := &s3.PutObjectInput{
		Bucket:        aws.String(s.bucket),
		Key:           aws.String(fk),
		Body:          reader,
		ContentLength: aws.Int64(size),
		ContentType:   aws.String(contentType),
	}
	if s.sse {
		input.ServerSideEncryption = types.ServerSideEncryptionAes256
	}
	_, err = s.client.PutObject(ctx, input)
	return err
}

func (s *S3Store) Open(ctx context.Context, key string, requested *ByteRange) (Object, error) {
	fk, err := s.fullKey(key)
	if err != nil {
		return Object{}, err
	}
	input := &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(fk),
	}
	if requested != nil {
		if requested.Start < 0 || requested.End < requested.Start {
			return Object{}, errors.New("invalid byte range")
		}
		input.Range = aws.String(fmt.Sprintf("bytes=%d-%d", requested.Start, requested.End))
	}
	output, err := s.client.GetObject(ctx, input)
	if err != nil {
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) && (apiErr.ErrorCode() == "NoSuchKey" || apiErr.ErrorCode() == "NotFound") {
			return Object{}, ErrNotFound
		}
		return Object{}, err
	}
	result := Object{
		Body:        output.Body,
		Size:        aws.ToInt64(output.ContentLength),
		TotalSize:   aws.ToInt64(output.ContentLength),
		ContentType: aws.ToString(output.ContentType),
	}
	if requested != nil {
		result.Range = &ByteRange{Start: requested.Start, End: requested.Start + result.Size - 1}
		if output.ContentRange != nil {
			var start, end, total int64
			if _, scanErr := fmt.Sscanf(*output.ContentRange, "bytes %d-%d/%d", &start, &end, &total); scanErr == nil {
				result.Range = &ByteRange{Start: start, End: end}
				result.TotalSize = total
			}
		}
	}
	return result, nil
}

func (s *S3Store) Delete(ctx context.Context, key string) error {
	fk, err := s.fullKey(key)
	if err != nil {
		return err
	}
	_, err = s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(fk),
	})
	return err
}
