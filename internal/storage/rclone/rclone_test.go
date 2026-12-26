package rclone

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/c-mueller/ts-restic-server/internal/middleware"
	"github.com/c-mueller/ts-restic-server/internal/storage"
)

// The upstream must see the same repository path as the ACL.
func TestRepoPathReachesUpstreamUnchanged(t *testing.T) {
	var got string
	upstream := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = r.URL.Path + "|" + r.URL.RawQuery
	}))
	defer upstream.Close()
	b := New(upstream.URL, "", "")

	for _, repo := range []string{"team/host", "a?b", "a#b", "a%2Fb", "%2e%2e/b", "a b", "caf\u00e9"} {
		ctx := middleware.ContextWithRepoPrefix(context.Background(), repo)
		if err := b.DeleteBlob(ctx, storage.BlobLocks, "abcd"); err != nil {
			t.Fatal(err)
		}
		if want := "/" + repo + "/locks/abcd|"; got != want {
			t.Errorf("repo %q: upstream got %q, want %q", repo, got, want)
		}
	}
}

// stalledUpload sends half a blob, gives it time to reach the upstream and breaks off.
type stalledUpload struct {
	half     io.Reader
	upstream <-chan struct{}
}

func (u stalledUpload) Read(p []byte) (int, error) {
	if n, err := u.half.Read(p); err == nil {
		return n, nil
	}
	select {
	case <-u.upstream:
	case <-time.After(300 * time.Millisecond):
	}
	return 0, io.ErrUnexpectedEOF
}

// Nothing may reach the upstream before the client has sent the whole blob.
func TestSaveBlob_AbortedUploadIsNotSent(t *testing.T) {
	seen := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { close(seen) }))
	defer upstream.Close()

	upload := stalledUpload{half: strings.NewReader(strings.Repeat("x", 100_000)), upstream: seen}
	if err := New(upstream.URL, "", "").SaveBlob(context.Background(), storage.BlobData, "abcd", upload); err == nil {
		t.Error("want an error for an aborted upload")
	}
	select {
	case <-seen:
		t.Error("the upstream got a request for an aborted upload")
	default:
	}
}
