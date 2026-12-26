package integration

import (
	"context"
	"runtime"
	"testing"
	"time"

	nfsbackend "github.com/c-mueller/ts-restic-server/internal/storage/nfs"
	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

func requireLinux(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("NFS container tests connect to the container's IP, which requires Linux; skipping on " + runtime.GOOS)
	}
}

func TestNFSBackend(t *testing.T) {
	t.Parallel()
	requireIntegration(t)
	requireDocker(t)
	requireLinux(t)

	ctx := context.Background()

	ctr, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			FromDockerfile: testcontainers.FromDockerfile{
				Context:   "testdata/nfs",
				KeepImage: true,
			},
			HostConfigModifier: func(hc *container.HostConfig) {
				// Ganesha opens files by handle.
				hc.CapAdd = []string{"DAC_READ_SEARCH"}
			},
			WaitingFor: wait.ForLog("NFS SERVER INITIALIZED").WithStartupTimeout(60 * time.Second),
		},
		Started: true,
	})
	if err != nil {
		t.Fatalf("start NFS container: %v", err)
	}
	t.Cleanup(func() { ctr.Terminate(ctx) })

	// The client asks the portmapper on port 111, so mapped ports do not work.
	host, err := ctr.ContainerIP(ctx)
	if err != nil {
		t.Fatalf("get container IP: %v", err)
	}

	backend, err := nfsbackend.New(host, "/nfsshare", "restic-integration", 0, 0)
	if err != nil {
		t.Fatalf("create nfs backend: %v", err)
	}
	t.Cleanup(func() { backend.Close() })

	runBackendSuite(t, backend)
}
