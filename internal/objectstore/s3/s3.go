// Package s3 is an ObjectStore backed by Amazon S3 or a compatible server.
package s3

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/minio/minio-go/v7/pkg/s3utils"

	"github.com/CePseudoBE/gemel/objectstore"
)

// ErrInvalidConfig reports a Config with a missing or malformed field.
var ErrInvalidConfig = errors.New("invalid S3 config")

const (
	unknownSize = -1
	// Each upload of unknown size buffers one part in memory; 10 000 parts of 16 MiB still allow 156 GiB.
	partSize = 16 << 20
)

// Config names an existing bucket and the keys that may list, read, write and delete its objects and abort multipart uploads.
type Config struct {
	// Endpoint is the server without the bucket, such as "https://s3.eu-west-3.amazonaws.com"; on AWS, Region decides the host.
	Endpoint  string
	Region    string
	Bucket    string
	AccessKey string
	SecretKey string
}

// Store is an ObjectStore backed by one bucket; it is safe for concurrent use.
type Store struct {
	client *minio.Client
	bucket string
}

// New validates cfg; it does not connect.
func New(cfg Config) (*Store, error) {
	if cfg.Region == "" || cfg.Bucket == "" || cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, fmt.Errorf("%w: region, bucket, access key and secret key are required", ErrInvalidConfig)
	}
	endpoint, err := url.Parse(cfg.Endpoint)
	if err != nil || (endpoint.Scheme != "https" && endpoint.Scheme != "http") || endpoint.Hostname() == "" ||
		*endpoint != (url.URL{Scheme: endpoint.Scheme, Host: endpoint.Host}) {
		return nil, fmt.Errorf("%w: endpoint must be like https://s3.eu-west-3.amazonaws.com, without the bucket", ErrInvalidConfig)
	}
	client, err := minio.New(endpoint.Host, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure: endpoint.Scheme == "https",
		Region: cfg.Region,
	})
	if err := errors.Join(err, s3utils.CheckValidBucketNameStrict(cfg.Bucket)); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	return &Store{client: client, bucket: cfg.Bucket}, nil
}

// wrappedErrors hides io.ErrUnexpectedEOF from minio-go, which takes it for a normal end and would store a truncated file.
type wrappedErrors struct {
	r io.Reader
}

func (w wrappedErrors) Read(p []byte) (int, error) {
	n, err := w.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		err = fmt.Errorf("read content: %w", err)
	}
	return n, err
}

// objectName marks folders with a '=', which no key contains, because servers that store objects as files
// cannot keep both "a" and "a/b".
func objectName(key string) string {
	return strings.ReplaceAll(key, "/", "=/")
}

// Put uploads r in parts, which S3 assembles under key only once the last one has arrived.
func (s *Store) Put(ctx context.Context, key string, r io.Reader) error {
	if err := objectstore.ValidateKey(key); err != nil {
		return err
	}
	options := minio.PutObjectOptions{ContentType: "application/octet-stream", PartSize: partSize}
	if _, err := s.client.PutObject(ctx, s.bucket, objectName(key), wrappedErrors{r}, unknownSize, options); err != nil {
		return fmt.Errorf("put %s: %w", key, err)
	}
	return nil
}

// List reads the whole bucket, where objects that Gemel did not write are left out.
func (s *Store) List(ctx context.Context) ([]objectstore.Object, error) {
	var objects []objectstore.Object
	for info := range s.client.ListObjectsIter(ctx, s.bucket, minio.ListObjectsOptions{Recursive: true}) {
		if info.Err != nil {
			return nil, fmt.Errorf("list files: %w", info.Err)
		}
		key := strings.ReplaceAll(info.Key, "=/", "/")
		if objectstore.ValidateKey(key) != nil || objectName(key) != info.Key {
			continue
		}
		objects = append(objects, objectstore.Object{Key: key, Size: info.Size, ModifiedAt: info.LastModified.UTC()})
	}
	// The client ends the listing without an error when ctx is done between two pages.
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("list files: %w", err)
	}
	slices.SortFunc(objects, func(a, b objectstore.Object) int { return strings.Compare(a.Key, b.Key) })
	return objects, nil
}

// Delete removes the object under key; a versioned bucket keeps its old versions.
func (s *Store) Delete(ctx context.Context, key string) error {
	if err := objectstore.ValidateKey(key); err != nil {
		return err
	}
	if err := s.client.RemoveObject(ctx, s.bucket, objectName(key), minio.RemoveObjectOptions{}); err != nil {
		return fmt.Errorf("delete %s: %w", key, err)
	}
	return nil
}

// SignedURL returns a URL on the S3 server, valid for ttl.
func (s *Store) SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if err := errors.Join(objectstore.ValidateKey(key), objectstore.ValidateTTL(ttl)); err != nil {
		return "", err
	}
	signed, err := s.client.PresignedGetObject(ctx, s.bucket, objectName(key), ttl, nil)
	if err != nil {
		return "", fmt.Errorf("sign URL of %s: %w", key, err)
	}
	return signed.String(), nil
}
