package api

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/objectstore"
)

const (
	maxFileBytes = 1 << 30
	maxUploads   = 2
	maxRelays    = 32
	// fileTimeout replaces the server's timeouts, which are too short for a large 3D file.
	fileTimeout       = 15 * time.Minute
	relayStartTimeout = 30 * time.Second
)

// Files keeps the 3D files that places name.
type Files interface {
	objectstore.ObjectStore
	objectstore.ObjectManager
}

// access tells the viewer what to offer; the routes themselves check it again.
type access struct {
	// Login means that /login and /logout exist.
	Login       bool `json:"login"`
	ManageFiles bool `json:"manageFiles"`
}

type storedFile struct {
	Name       string    `json:"name"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt"`
}

func (h handler) getAccess(w http.ResponseWriter, r *http.Request) {
	grants, ok := h.identify(w, r)
	if !ok {
		return
	}
	login := h.GrantsOf != nil
	h.writeJSON(r.Context(), w, http.StatusOK, access{Login: login, ManageFiles: login && h.Files != nil && core.CanManageFiles(grants)})
}

// forFileManagers refuses everyone but admins of the whole twin, and everyone when the API is open.
func (h handler) forFileManagers(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		grants, ok := h.identify(w, r)
		if !ok {
			return
		}
		if h.GrantsOf == nil || !core.CanManageFiles(grants) {
			h.writeJSON(r.Context(), w, http.StatusForbidden, problem{
				Type: "about:blank", Title: "Managing files needs auth and an admin grant over the whole twin",
			})
			return
		}
		if h.Files == nil {
			h.writeJSON(r.Context(), w, http.StatusNotFound, problem{Type: "about:blank", Title: "No assets are configured"})
			return
		}
		next(w, r)
	}
}

func (h handler) listFiles(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	objects, err := h.Files.List(ctx)
	if err != nil {
		h.fileFailed(r.Context(), w, "list files", err)
		return
	}
	files := make([]storedFile, 0, len(objects))
	for _, o := range objects {
		files = append(files, storedFile{Name: o.Key, Size: o.Size, ModifiedAt: o.ModifiedAt})
	}
	h.writeJSON(r.Context(), w, http.StatusOK, files)
}

func (h handler) putFile(w http.ResponseWriter, r *http.Request) {
	ctx, key := r.Context(), r.PathValue("key")
	if err := objectstore.ValidateKey(key); err != nil {
		h.writeJSON(ctx, w, http.StatusBadRequest, invalidFileName())
		return
	}
	if r.ContentLength > maxFileBytes {
		h.writeJSON(ctx, w, http.StatusRequestEntityTooLarge, fileTooLarge())
		return
	}
	select {
	case h.uploadSlots <- struct{}{}:
		defer func() { <-h.uploadSlots }()
	default:
		h.writeBusy(ctx, w, "Too many uploads")
		return
	}
	// Both deadlines move, because the answer is written after the whole upload.
	controller, deadline := http.NewResponseController(w), time.Now().Add(fileTimeout)
	if err := errors.Join(controller.SetReadDeadline(deadline), controller.SetWriteDeadline(deadline)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		h.fileFailed(ctx, w, "put file", err)
		return
	}
	body := bufio.NewReader(http.MaxBytesReader(w, r.Body, maxFileBytes))
	if _, err := body.Peek(1); errors.Is(err, io.EOF) {
		h.writeJSON(ctx, w, http.StatusBadRequest, problem{Type: "about:blank", Title: "The file is empty"})
		return
	}
	putCtx, cancel := context.WithTimeout(ctx, fileTimeout)
	defer cancel()
	err := h.Files.Put(putCtx, key, body)
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		h.writeJSON(ctx, w, http.StatusRequestEntityTooLarge, fileTooLarge())
		return
	}
	if err != nil {
		h.fileFailed(ctx, w, "put file", err)
		return
	}
	h.Logger.InfoContext(ctx, "file uploaded", "key", key)
	w.WriteHeader(http.StatusNoContent)
}

func (h handler) deleteFile(w http.ResponseWriter, r *http.Request) {
	ctx, key := r.Context(), r.PathValue("key")
	deleteCtx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := h.Files.Delete(deleteCtx, key)
	if errors.Is(err, objectstore.ErrInvalidKey) {
		h.writeJSON(ctx, w, http.StatusBadRequest, invalidFileName())
		return
	}
	if err != nil {
		h.fileFailed(ctx, w, "delete file", err)
		return
	}
	h.Logger.InfoContext(ctx, "file deleted", "key", key)
	w.WriteHeader(http.StatusNoContent)
}

func fileTooLarge() problem {
	return problem{Type: "about:blank", Title: fmt.Sprintf("A file holds at most %d bytes", maxFileBytes)}
}

func invalidFileName() problem {
	return problem{
		Type: "about:blank", Title: "Invalid file name",
		Detail: fmt.Sprintf("at most %d letters, digits, '.', '_' and '-', in folders separated by '/'", objectstore.MaxKeyLen),
	}
}

func (h handler) fileFailed(ctx context.Context, w http.ResponseWriter, what string, err error) {
	// A sender who gave up is not an error of the server.
	if ctx.Err() == nil {
		h.Logger.ErrorContext(ctx, what, "err", err)
	}
	h.writeJSON(ctx, w, http.StatusInternalServerError, internalError)
}

func newRelay() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: true, DisableCompression: true,
			DialContext:         (&net.Dialer{Timeout: relayStartTimeout}).DialContext,
			TLSHandshakeTimeout: relayStartTimeout, ResponseHeaderTimeout: relayStartTimeout, IdleConnTimeout: time.Minute,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// relayFile passes on the file behind link, so that browsers need no access to the server that keeps it.
func (h handler) relayFile(w http.ResponseWriter, r *http.Request, link string) {
	ctx := r.Context()
	select {
	case h.relaySlots <- struct{}{}:
		defer func() { <-h.relaySlots }()
	default:
		h.writeBusy(ctx, w, "Too many downloads")
		return
	}
	// The server's own timeout is shorter than the wait for the file server.
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(fileTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		h.relayFailed(ctx, w, err)
		return
	}
	relayCtx, cancel := context.WithTimeout(ctx, fileTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(relayCtx, http.MethodGet, link, http.NoBody)
	if err != nil {
		h.relayFailed(ctx, w, err)
		return
	}
	resp, err := h.relay.Do(req)
	if err != nil {
		h.relayFailed(ctx, w, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		h.writeJSON(ctx, w, http.StatusNotFound, problem{Type: "about:blank", Title: "The 3D file is not uploaded yet"})
		return
	}
	// Without its length, a file cut halfway would look complete to the browser.
	if resp.StatusCode != http.StatusOK || resp.ContentLength < 0 {
		h.relayFailed(ctx, w, fmt.Errorf("the file server answered %s", resp.Status))
		return
	}
	w.Header().Set("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
	// A stored HTML or SVG file must never run as a page of this site.
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method == http.MethodHead {
		return
	}
	if _, err := io.Copy(w, resp.Body); err != nil && ctx.Err() == nil {
		h.Logger.WarnContext(ctx, "pass on file", "err", err)
	}
}

func (h handler) relayFailed(ctx context.Context, w http.ResponseWriter, err error) {
	// The URL of the request is a working link to the file, so it stays out of the logs.
	if wrapped, ok := errors.AsType[*url.Error](err); ok {
		err = wrapped.Err
	}
	if ctx.Err() == nil {
		h.Logger.ErrorContext(ctx, "read file", "err", err)
	}
	h.writeJSON(ctx, w, http.StatusBadGateway, problem{Type: "about:blank", Title: "The file server cannot be read"})
}
