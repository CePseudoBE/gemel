//go:build integration

package s3_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/CePseudoBE/gemel/internal/objectstore/s3"
	"github.com/CePseudoBE/gemel/objectstore"
	"github.com/CePseudoBE/gemel/objectstore/storetest"
)

const (
	image     = "versity/versitygw:v1.12.0"
	accessKey = "gemel"
	secretKey = "gemel-secret"
	region    = "us-east-1"
)

var (
	endpoint    string
	bucketCount atomic.Int64
)

func TestMain(m *testing.M) {
	code, err := runWithServer(m)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	os.Exit(code)
}

func runWithServer(m *testing.M) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	container, err := testcontainers.Run(ctx, image,
		testcontainers.WithExposedPorts("7070/tcp"),
		testcontainers.WithEnv(map[string]string{"ROOT_ACCESS_KEY": accessKey, "ROOT_SECRET_KEY": secretKey}),
		testcontainers.WithCmd("posix", "/tmp"),
		testcontainers.WithWaitStrategy(wait.ForListeningPort("7070/tcp")),
	)
	defer func() { _ = testcontainers.TerminateContainer(container) }()
	if err != nil {
		return 0, fmt.Errorf("start S3 server: %w", err)
	}
	if endpoint, err = container.PortEndpoint(ctx, "7070/tcp", ""); err != nil {
		return 0, fmt.Errorf("find S3 server: %w", err)
	}
	return m.Run(), nil
}

// newStore returns a store on a new bucket, with a plain client to look at that bucket.
func newStore(t *testing.T) (s *s3.Store, admin *minio.Client, bucket string) {
	t.Helper()
	admin, err := minio.New(endpoint, &minio.Options{Creds: credentials.NewStaticV4(accessKey, secretKey, ""), Region: region})
	if err != nil {
		t.Fatal(err)
	}
	bucket = fmt.Sprintf("test-%d", bucketCount.Add(1))
	if err := admin.MakeBucket(t.Context(), bucket, minio.MakeBucketOptions{Region: region}); err != nil {
		t.Fatal(err)
	}
	s, err = s3.New(s3.Config{Endpoint: "http://" + endpoint, Region: region, Bucket: bucket, AccessKey: accessKey, SecretKey: secretKey})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return s, admin, bucket
}

func TestObjectStore(t *testing.T) {
	storetest.RunObjectStore(t, func(t *testing.T) objectstore.ObjectStore {
		t.Helper()
		s, _, _ := newStore(t)
		return s
	})
}

func TestUploadInSeveralParts(t *testing.T) {
	s, admin, bucket := newStore(t)
	content := bytes.Repeat([]byte("0123456789abcde\n"), 20<<20/16)
	if err := s.Put(t.Context(), "large.glb", bytes.NewReader(content)); err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	broken := io.MultiReader(bytes.NewReader(bytes.ToUpper(content)), iotest.ErrReader(io.ErrUnexpectedEOF))
	if err := s.Put(t.Context(), "large.glb", broken); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("Put() broken in the second part error = %v, want io.ErrUnexpectedEOF", err)
	}

	object, err := admin.GetObject(t.Context(), bucket, "large.glb", minio.GetObjectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer object.Close()
	if got, err := io.ReadAll(object); err != nil || !bytes.Equal(got, content) {
		t.Errorf("stored %d bytes, %v, want the %d bytes of the first upload", len(got), err, len(content))
	}
	for upload := range admin.ListIncompleteUploads(t.Context(), bucket, "", true) {
		t.Errorf("parts left behind: %s, %v", upload.Key, upload.Err)
	}
}

func TestObjectManager(t *testing.T) {
	storetest.RunObjectManager(t, func(t *testing.T) storetest.ManagedStore {
		t.Helper()
		s, _, _ := newStore(t)
		return s
	})
}

func TestListLeavesOutOtherObjects(t *testing.T) {
	s, admin, bucket := newStore(t)
	for _, name := range []string{"plain/folder.glb", "with space"} {
		if _, err := admin.PutObject(t.Context(), bucket, name, bytes.NewReader([]byte("x")), 1, minio.PutObjectOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if objects, err := s.List(t.Context()); err != nil || len(objects) != 0 {
		t.Errorf("List() = %v, %v, want nothing", objects, err)
	}
}
