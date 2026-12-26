package api

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/c-mueller/ts-restic-server/internal/middleware"
	"github.com/c-mueller/ts-restic-server/internal/storage"
	"github.com/labstack/echo/v5"
	"go.uber.org/zap"
)

func (h *Handler) HeadConfig(c *echo.Context) error {
	ctx := c.Request().Context()

	size, err := h.Backend.StatConfig(ctx)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return c.NoContent(http.StatusNotFound)
		}
		return c.NoContent(http.StatusInternalServerError)
	}

	c.Response().Header().Set("Content-Length", formatInt64(size))
	return c.NoContent(http.StatusOK)
}

func (h *Handler) GetConfig(c *echo.Context) error {
	ctx := c.Request().Context()
	reqID := middleware.GetRequestID(ctx)

	rc, err := h.Backend.GetConfig(ctx)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiError(c, http.StatusNotFound, "not found", "")
		}
		h.Logger.Error("get config failed", zap.String("request_id", reqID), zap.Error(err))
		return apiError(c, http.StatusInternalServerError, "internal server error", "")
	}
	defer rc.Close()

	return c.Stream(http.StatusOK, "application/octet-stream", rc)
}

// maxConfigSize is far above the roughly 150 bytes of a restic config.
const maxConfigSize = 1 << 20

func (h *Handler) SaveConfig(c *echo.Context) error {
	ctx := c.Request().Context()
	reqID := middleware.GetRequestID(ctx)

	defer c.Request().Body.Close()

	// Read the body first: a slow upload must not outdate the check below.
	data, err := io.ReadAll(http.MaxBytesReader(c.Response(), c.Request().Body, maxConfigSize))
	if err != nil {
		if tooLarge := (*http.MaxBytesError)(nil); errors.As(err, &tooLarge) {
			return apiError(c, http.StatusRequestEntityTooLarge, "request entity too large", "the config is too large")
		}
		return apiError(c, http.StatusBadRequest, "bad request", "could not read the request body")
	}
	h.configMu.Lock()
	defer h.configMu.Unlock()

	// Append-only clients may create the config but not replace it: a
	// replaced config locks everyone out of the repository.
	if h.AppendOnly || middleware.IsAppendOnly(ctx) {
		_, err := h.Backend.StatConfig(ctx)
		if err == nil {
			return apiError(c, http.StatusForbidden, "forbidden", "append-only mode: the config already exists")
		}
		if !errors.Is(err, storage.ErrNotFound) {
			h.Logger.Error("stat config failed", zap.String("request_id", reqID), zap.Error(err))
			return apiError(c, http.StatusInternalServerError, "internal server error", "")
		}
	}

	err = h.Backend.SaveConfig(ctx, bytes.NewReader(data))
	if err != nil {
		if errors.Is(err, storage.ErrQuotaExceeded) {
			return apiError(c, http.StatusInsufficientStorage, "quota exceeded", "storage quota has been exceeded")
		}
		h.Logger.Error("save config failed", zap.String("request_id", reqID), zap.Error(err))
		return apiError(c, http.StatusInternalServerError, "internal server error", "")
	}

	return c.NoContent(http.StatusOK)
}

func formatInt64(n int64) string {
	return strconv.FormatInt(n, 10)
}
