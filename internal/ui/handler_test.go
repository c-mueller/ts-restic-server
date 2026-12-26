package ui

import (
	"bytes"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/c-mueller/ts-restic-server/internal/stats"
	"github.com/c-mueller/ts-restic-server/internal/storage"
	"github.com/c-mueller/ts-restic-server/internal/storage/filesystem"
	"github.com/labstack/echo/v5"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

const statsDisabledHint = "stats.enabled"

func serveUI(t *testing.T, store *stats.Store, path string) string {
	t.Helper()
	e := echo.New()
	if err := RegisterRoutes(e, store, nil, zap.NewNop(), "", ""); err != nil {
		t.Fatalf("RegisterRoutes: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: status = %d, want %d", path, rec.Code, http.StatusOK)
	}
	return rec.Body.String()
}

func TestPages_WithoutStatsStore_ShowDisabledHint(t *testing.T) {
	for _, path := range []string{"/-/ui/", "/-/ui/repos/", "/-/ui/repos/host/backup/"} {
		body := serveUI(t, nil, path)
		if !strings.Contains(body, statsDisabledHint) {
			t.Errorf("GET %s: page should tell that stats are disabled (missing %q)", path, statsDisabledHint)
		}
		if strings.Contains(body, "No repository statistics recorded yet") {
			t.Errorf("GET %s: page should not claim that statistics are merely empty", path)
		}
	}
}

func TestPages_WithStatsStore_ShowData(t *testing.T) {
	store, err := stats.New(filepath.Join(t.TempDir(), "stats.db"))
	if err != nil {
		t.Fatalf("stats.New: %v", err)
	}
	defer store.Close()
	if err := store.RecordWrite("host/backup", 2048); err != nil {
		t.Fatalf("RecordWrite: %v", err)
	}

	for _, path := range []string{"/-/ui/", "/-/ui/repos/"} {
		body := serveUI(t, store, path)
		if strings.Contains(body, statsDisabledHint) {
			t.Errorf("GET %s: page should not show the stats disabled hint", path)
		}
		if !strings.Contains(body, "host/backup") {
			t.Errorf("GET %s: page should list repository host/backup", path)
		}
	}
}

func TestDeleteLock_OnlyDeletesLocksOfTheRepo(t *testing.T) {
	backend, err := filesystem.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := repoCtx("host/backup")
	if err := backend.CreateRepo(ctx); err != nil {
		t.Fatal(err)
	}
	for _, b := range []struct {
		t    storage.BlobType
		name string
	}{{storage.BlobKeys, "aaaa"}, {storage.BlobLocks, "bbbb"}} {
		if err := backend.SaveBlob(ctx, b.t, b.name, strings.NewReader("x")); err != nil {
			t.Fatal(err)
		}
	}

	e := echo.New()
	if err := RegisterRoutes(e, nil, backend, zap.NewNop(), "", ""); err != nil {
		t.Fatal(err)
	}
	post := func(target, lock string) int {
		form := url.Values{"lock_name": {lock}, "csrf_token": {"token"}}
		req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
		req.AddCookie(&http.Cookie{Name: "csrf_token", Value: "token"})
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec.Code
	}

	post("/-/ui/repos/host/backup/delete-lock", "../keys/aaaa")
	if code := post("/-/ui/repos/host/x/../backup/delete-lock", "bbbb"); code != http.StatusBadRequest {
		t.Errorf("repo path with ..: status = %d, want 400", code)
	}
	if _, err := backend.StatBlob(ctx, storage.BlobKeys, "aaaa"); err != nil {
		t.Errorf("key must survive a lock name that is not a lock: %v", err)
	}
	if _, err := backend.StatBlob(ctx, storage.BlobLocks, "bbbb"); err != nil {
		t.Fatalf("lock must survive a rejected repo path: %v", err)
	}

	if code := post("/-/ui/repos/host/backup/delete-lock", "bbbb"); code != http.StatusSeeOther {
		t.Fatalf("delete lock: status = %d, want 303", code)
	}
	if _, err := backend.StatBlob(ctx, storage.BlobLocks, "bbbb"); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("lock should be deleted, StatBlob error = %v", err)
	}
}

func TestDeleteLock_KeepsErrorDetailsInTheLog(t *testing.T) {
	dir := t.TempDir()
	backend, err := filesystem.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	core, logs := observer.New(zap.ErrorLevel)
	e := echo.New()
	if err := RegisterRoutes(e, nil, backend, zap.New(core), "", ""); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/-/ui/repos/missing/delete-lock", strings.NewReader("lock_name=abcd&csrf_token=t"))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: "t"})
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if got := rec.Header().Get("Location"); !strings.Contains(got, "type=danger") || strings.Contains(got, filepath.Base(dir)) {
		t.Errorf("redirect to %q, want a failure without the storage path", got)
	}
	if logs.Len() != 1 || !strings.Contains(fmt.Sprint(logs.All()[0].ContextMap()["error"]), dir) {
		t.Errorf("log = %v, want one entry with the backend error", logs.All())
	}
}

func TestRepoLinks_EscapeRepoPath(t *testing.T) {
	store, err := stats.New(filepath.Join(t.TempDir(), "stats.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	backend, err := filesystem.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const repo = "a?b#c,d/50%25"
	if err := store.RecordWrite(repo, 1); err != nil {
		t.Fatal(err)
	}
	ctx := repoCtx(repo)
	if err := backend.CreateRepo(ctx); err != nil {
		t.Fatal(err)
	}
	if err := backend.SaveBlob(ctx, storage.BlobLocks, "abcd", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	e := echo.New()
	if err := RegisterRoutes(e, store, backend, zap.NewNop(), "", ""); err != nil {
		t.Fatal(err)
	}
	get := func(target string) string {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec.Body.String()
	}

	const link = "/-/ui/repos/a%3Fb%23c%2Cd/50%2525/"
	for _, page := range []string{"/-/ui/", "/-/ui/repos/"} {
		if !strings.Contains(get(page), `href="`+link+`"`) {
			t.Errorf("GET %s: missing link %s", page, link)
		}
	}
	// The link leads to the same repository, and so does its form.
	if body := get(link); !strings.Contains(body, `action="`+link+`delete-lock"`) || !strings.Contains(body, "abcd") {
		t.Errorf("GET %s: form or lock missing:\n%s", link, body)
	}
	req := httptest.NewRequest(http.MethodPost, link+"delete-lock", strings.NewReader("lock_name=abcd&csrf_token=t"))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: "t"})
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if got := rec.Header().Get("Location"); !strings.HasPrefix(got, link+"?") {
		t.Errorf("redirect to %q, want %s", got, link)
	}
}

func TestDeleteLock_LimitsBody(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	e := echo.New()
	if err := RegisterRoutes(e, nil, nil, zap.NewNop(), "", ""); err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	w, err := form.CreateFormFile("lock_name", "x")
	if err != nil {
		t.Fatal(err)
	}
	w.Write(make([]byte, 40<<20))
	form.Close()

	req := httptest.NewRequest(http.MethodPost, "/-/ui/repos/host/delete-lock", &body)
	req.Header.Set(echo.HeaderContentType, form.FormDataContentType())
	e.ServeHTTP(httptest.NewRecorder(), req)
	if files, _ := os.ReadDir(os.TempDir()); len(files) != 0 {
		t.Errorf("upload left %d temporary files", len(files))
	}
}
