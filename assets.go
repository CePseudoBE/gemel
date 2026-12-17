package gemel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/api"
	"github.com/CePseudoBE/gemel/internal/objectstore/localfs"
	"github.com/CePseudoBE/gemel/internal/objectstore/s3"
	"github.com/CePseudoBE/gemel/objectstore"
)

const filesPath = "/files"

// S3 names an existing bucket and the keys that may read and write it.
type S3 = s3.Config

// Assets is where the 3D files of the building model are kept; exactly one of Folder and S3 is set.
type Assets struct {
	// Folder is created if missing; Gemel serves its files through links that expire.
	Folder string
	// S3 is a bucket that only Gemel talks to: it passes the files on to the browsers.
	S3 *S3
}

// openAssets is an object store, with the handler of its own links when it has one.
type openAssets struct {
	api.Files
	files http.Handler
	close func() error
}

// validate does not touch the folder or connect to S3.
func (a Assets) validate() error {
	if (a.Folder == "") == (a.S3 == nil) {
		return fmt.Errorf("%w: assets need exactly one of a folder and S3", ErrInvalidConfig)
	}
	if a.S3 != nil {
		if _, err := s3.New(*a.S3); err != nil {
			return fmt.Errorf("%w: assets: %w", ErrInvalidConfig, err)
		}
	}
	return nil
}

// open needs valid assets.
func (a Assets) open(now func() time.Time, logger *slog.Logger) (*openAssets, error) {
	if a.S3 != nil {
		bucket, err := s3.New(*a.S3)
		if err != nil {
			return nil, fmt.Errorf("assets: %w", err)
		}
		return &openAssets{Files: bucket, close: func() error { return nil }}, nil
	}
	folder, err := localfs.Open(localfs.Config{Folder: a.Folder, BaseURL: filesPath, Now: now, Logger: logger})
	if err != nil {
		return nil, fmt.Errorf("assets: %w", err)
	}
	return &openAssets{Files: folder, files: http.StripPrefix(filesPath, folder), close: folder.Close}, nil
}

// Upload stores a 3D file under key, the asset name used by the places of the building model, replacing any previous one.
func Upload(ctx context.Context, assets Assets, key string, r io.Reader) (err error) {
	if err := assets.validate(); err != nil {
		return err
	}
	opened, err := assets.open(time.Now, slog.Default())
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, opened.close()) }()
	return opened.Put(ctx, key, r)
}

// validateModelFiles rejects a model that names a file which no object store could keep.
func validateModelFiles(model []core.Entity) error {
	for _, e := range model {
		if e.Place.Kind != core.PlaceModelNode {
			continue
		}
		if err := objectstore.ValidateKey(e.Place.Node.Asset); err != nil {
			return fmt.Errorf("%w: model entity %s: asset: %w", ErrInvalidConfig, e.ID, err)
		}
	}
	return nil
}
