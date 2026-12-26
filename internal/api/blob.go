package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/c-mueller/ts-restic-server/internal/middleware"
	"github.com/c-mueller/ts-restic-server/internal/storage"
	"github.com/labstack/echo/v5"
	"go.uber.org/zap"
)

func (h *Handler) HeadBlob(c *echo.Context) error {
	ctx := c.Request().Context()
	t, name := blobParams(c)

	if !storage.ValidBlobTypes[t] {
		return apiError(c, http.StatusBadRequest, "invalid blob type", fmt.Sprintf("unknown type %q", string(t)))
	}
	if !storage.ValidBlobName(name) {
		return apiError(c, http.StatusBadRequest, "invalid blob name", "blob name must be a hex string")
	}

	size, err := h.Backend.StatBlob(ctx, t, name)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return c.NoContent(http.StatusNotFound)
		}
		return c.NoContent(http.StatusInternalServerError)
	}

	c.Response().Header().Set("Content-Length", formatInt64(size))
	c.Response().Header().Set("Accept-Ranges", "bytes")
	return c.NoContent(http.StatusOK)
}

func (h *Handler) GetBlob(c *echo.Context) error {
	ctx := c.Request().Context()
	reqID := middleware.GetRequestID(ctx)
	t, name := blobParams(c)

	if !storage.ValidBlobTypes[t] {
		return apiError(c, http.StatusBadRequest, "invalid blob type", fmt.Sprintf("unknown type %q", string(t)))
	}
	if !storage.ValidBlobName(name) {
		return apiError(c, http.StatusBadRequest, "invalid blob name", "blob name must be a hex string")
	}

	offset, length, rangeRequested := parseRange(c)

	// Ranges need the size, and so does Content-Length: without that, a read
	// error halfway would look like the end of the blob.
	totalSize, err := h.Backend.StatBlob(ctx, t, name)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiError(c, http.StatusNotFound, "not found", "")
		}
		h.Logger.Error("stat blob failed", zap.String("request_id", reqID), zap.Error(err))
		return apiError(c, http.StatusInternalServerError, "internal server error", "")
	}

	if rangeRequested {
		// Validate range start
		if offset >= totalSize {
			c.Response().Header().Set("Content-Range", fmt.Sprintf("bytes */%d", totalSize))
			return apiError(c, http.StatusRequestedRangeNotSatisfiable, "range not satisfiable", "")
		}

		// Clamp length to available data
		if length <= 0 || offset+length > totalSize {
			length = totalSize - offset
		}
	}

	rc, err := h.Backend.GetBlob(ctx, t, name, offset, length)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiError(c, http.StatusNotFound, "not found", "")
		}
		h.Logger.Error("get blob failed", zap.String("request_id", reqID), zap.Error(err))
		return apiError(c, http.StatusInternalServerError, "internal server error", "")
	}
	defer rc.Close()

	c.Response().Header().Set("Accept-Ranges", "bytes")
	if !rangeRequested {
		c.Response().Header().Set("Content-Length", formatInt64(totalSize))
		return c.Stream(http.StatusOK, "application/octet-stream", rc)
	}
	c.Response().Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, offset+length-1, totalSize))
	c.Response().Header().Set("Content-Length", formatInt64(length))
	return c.Stream(http.StatusPartialContent, "application/octet-stream", rc)
}

func (h *Handler) SaveBlob(c *echo.Context) error {
	ctx := c.Request().Context()
	reqID := middleware.GetRequestID(ctx)
	t, name := blobParams(c)

	if !storage.ValidBlobTypes[t] {
		return apiError(c, http.StatusBadRequest, "invalid blob type", fmt.Sprintf("unknown type %q", string(t)))
	}
	if !storage.ValidBlobName(name) {
		return apiError(c, http.StatusBadRequest, "invalid blob name", "blob name must be a hex string")
	}

	defer c.Request().Body.Close()

	// Append-only clients never replace a blob, except for the rest of an
	// aborted upload: its content does not match its name.
	// shortcut: an upload that started before the blob existed can still replace
	// it, use conditional writes in the backends if that ever matters.
	if h.AppendOnly || middleware.IsAppendOnly(ctx) {
		stored, err := h.isStored(ctx, t, name)
		if err != nil {
			h.Logger.Error("check for existing blob failed", zap.String("request_id", reqID), zap.Error(err))
			return apiError(c, http.StatusInternalServerError, "internal server error", "")
		}
		if stored {
			io.Copy(io.Discard, c.Request().Body) // lets the client finish its request
			return c.NoContent(http.StatusOK)
		}
	}

	err := h.Backend.SaveBlob(ctx, t, name, c.Request().Body)
	if err != nil {
		if errors.Is(err, storage.ErrQuotaExceeded) {
			return apiError(c, http.StatusInsufficientStorage, "quota exceeded", "storage quota has been exceeded")
		}
		h.Logger.Error("save blob failed", zap.String("request_id", reqID), zap.Error(err))
		return apiError(c, http.StatusInternalServerError, "internal server error", "")
	}

	return c.NoContent(http.StatusOK)
}

// isStored reports whether a blob exists and is complete: restic names every
// blob after the SHA-256 of its content.
func (h *Handler) isStored(ctx context.Context, t storage.BlobType, name string) (bool, error) {
	if _, err := h.Backend.StatBlob(ctx, t, name); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	rc, err := h.Backend.GetBlob(ctx, t, name, 0, 0)
	if err != nil {
		return false, err
	}
	defer rc.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, rc); err != nil {
		return false, err
	}
	return strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), name), nil
}

func (h *Handler) DeleteBlob(c *echo.Context) error {
	ctx := c.Request().Context()
	reqID := middleware.GetRequestID(ctx)
	t, name := blobParams(c)

	if !storage.ValidBlobTypes[t] {
		return apiError(c, http.StatusBadRequest, "invalid blob type", fmt.Sprintf("unknown type %q", string(t)))
	}
	if !storage.ValidBlobName(name) {
		return apiError(c, http.StatusBadRequest, "invalid blob name", "blob name must be a hex string")
	}

	// Append-only: forbid deletion except for locks
	if h.AppendOnly && t != storage.BlobLocks {
		return apiError(c, http.StatusForbidden, "forbidden", "append-only mode: deletion is not allowed")
	}

	err := h.Backend.DeleteBlob(ctx, t, name)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiError(c, http.StatusNotFound, "not found", "")
		}
		h.Logger.Error("delete blob failed", zap.String("request_id", reqID), zap.Error(err))
		return apiError(c, http.StatusInternalServerError, "internal server error", "")
	}

	return c.NoContent(http.StatusOK)
}

func blobParams(c *echo.Context) (storage.BlobType, string) {
	return storage.BlobType(strings.ToLower(c.Param("type"))), c.Param("name")
}

func parseRange(c *echo.Context) (offset, length int64, rangeRequested bool) {
	rangeHeader := c.Request().Header.Get("Range")
	if rangeHeader == "" {
		return 0, 0, false
	}

	// Parse "bytes=start-end"
	if !strings.HasPrefix(rangeHeader, "bytes=") {
		return 0, 0, false
	}

	parts := strings.SplitN(rangeHeader[6:], "-", 2)
	if len(parts) != 2 || parts[0] == "" {
		return 0, 0, false
	}

	start, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || start < 0 {
		return 0, 0, false
	}

	// "bytes=100-" means from offset 100 to EOF (RFC 7233)
	if parts[1] == "" {
		return start, 0, true
	}

	end, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || end < 0 {
		return 0, 0, false
	}

	if end < start {
		return 0, 0, false
	}

	return start, end - start + 1, true
}
