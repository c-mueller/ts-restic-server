package webdav_test

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/c-mueller/ts-restic-server/internal/middleware"
	"github.com/c-mueller/ts-restic-server/internal/storage"
	"github.com/c-mueller/ts-restic-server/internal/storage/backendtest"
	webdavbackend "github.com/c-mueller/ts-restic-server/internal/storage/webdav"
	"golang.org/x/net/webdav"
)

func startWebDAVServer(t *testing.T) string {
	t.Helper()
	handler := &webdav.Handler{
		FileSystem: webdav.NewMemFS(),
		LockSystem: webdav.NewMemLS(),
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	srv := &http.Server{Handler: handler}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })

	return fmt.Sprintf("http://%s", ln.Addr().String())
}

func TestErrors_404InPathIsNotNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	backend := webdavbackend.New(srv.URL, "", "", "")
	ctx := middleware.ContextWithRepoPrefix(t.Context(), "host404")

	if _, err := backend.StatConfig(ctx); err == nil || errors.Is(err, storage.ErrNotFound) {
		t.Errorf("StatConfig: %v, want the server error", err)
	}
	if _, err := backend.ListBlobs(ctx, storage.BlobKeys); err == nil {
		t.Error("ListBlobs hides the server error")
	}
}

func TestDeleteBlob_Unsharded(t *testing.T) {
	endpoint := startWebDAVServer(t)
	backend := webdavbackend.New(endpoint, "", "", "")
	if err := backend.CreateRepo(t.Context()); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPut, endpoint+"/data/aabb01", strings.NewReader("x"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	if err := backend.SaveBlob(t.Context(), storage.BlobData, "aabb02", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if err := backend.DeleteBlob(t.Context(), storage.BlobData, "aa"); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("DeleteBlob with the name of a shard directory: %v, want ErrNotFound", err)
	}
	if _, err := backend.StatBlob(t.Context(), storage.BlobData, "aabb02"); err != nil {
		t.Errorf("blob in the shard directory: %v", err)
	}
	if err := backend.DeleteBlob(t.Context(), storage.BlobData, "aabb01"); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.StatBlob(t.Context(), storage.BlobData, "aabb01"); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("blob from before sharding is still there: %v", err)
	}
}

func TestSuite(t *testing.T) {
	backendtest.RunSuite(t, func(t *testing.T) storage.Backend {
		endpoint := startWebDAVServer(t)
		return webdavbackend.New(endpoint, "", "", "")
	})
}
