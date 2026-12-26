package api

import (
	"sync"

	"github.com/c-mueller/ts-restic-server/internal/storage"
	"go.uber.org/zap"
)

type Handler struct {
	Backend    storage.Backend
	Logger     *zap.Logger
	AppendOnly bool

	// configMu keeps the append-only check and the write of a config together.
	configMu sync.Mutex
}
