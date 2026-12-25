// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package hostplugin

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/ectobase/ectobase/eri/conformance"
	"github.com/ectobase/ectobase/eri/eristatus"
	corev1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/core/v1alpha1"
)

func TestConformance(t *testing.T) {
	h := newHost(t, 40*diskBytes)
	var mu sync.Mutex // Held during a restart, which a call then waits for.
	var lis *bufconn.Listener
	var srv *grpc.Server
	serve := func() {
		lis, srv = bufconn.Listen(mib), grpc.NewServer()
		h.p.Register(srv)
		go func(s *grpc.Server, l net.Listener) { _ = s.Serve(l) }(srv, lis)
	}
	serve()
	restart := func(t *testing.T) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		srv.Stop()
		h.start()
		serve()
	}
	conn, err := grpc.NewClient("passthrough:///plugin", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			mu.Lock()
			defer mu.Unlock()
			return lis.DialContext(ctx)
		}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(); srv.Stop() })
	conformance.VolumePlugin(t, conformance.VolumePluginFixture{
		Dial: func(*testing.T) grpc.ClientConnInterface { return conn },
		NewConnection: func(_ *testing.T, volumeID, attachmentID string) *corev1alpha1.VolumeConnection {
			c := h.request(volumeID, attachmentID, 1, "").GetConnection()
			c.Credential = []byte("a secret nobody needs, of " + next())
			return c
		},
		BootID: func(*testing.T) string { return h.boot },
		LoseRecords: func(t *testing.T) func() {
			aside := filepath.Join(t.TempDir(), "records")
			if err := os.Rename(h.p.recordsFile(), aside); err != nil {
				t.Fatal(err)
			}
			restart(t)
			return func() {
				if err := os.Rename(aside, h.p.recordsFile()); err != nil {
					t.Fatal(err)
				}
				restart(t)
			}
		},
		Ephemeral: &conformance.EphemeralFixture{
			Write: func(t *testing.T, d *corev1alpha1.VolumeDevice) {
				f, err := os.OpenFile(d.GetBlockPath(), os.O_RDWR, 0)
				if err == nil {
					_, err = f.WriteAt([]byte("the guest was here"), mib)
					err = errors.Join(err, f.Close())
				}
				if err != nil {
					t.Fatal(err)
				}
			},
			Marked: func(t *testing.T, d *corev1alpha1.VolumeDevice) bool {
				raw, err := os.ReadFile(d.GetBlockPath())
				if err != nil || len(raw) != diskBytes {
					t.Fatalf("reading the disk: %d bytes, %v", len(raw), err)
				}
				return strings.Contains(string(raw), "the guest was here")
			},
			Fill: func(t *testing.T) func() {
				var fillers []string
				for {
					id := "filler-" + next()
					_, err := h.stage(h.request(id, id, 1, ""))
					if eristatus.Reason(err) == eristatus.ReasonInsufficientCapacity {
						break
					} else if err != nil {
						t.Fatal(err)
					}
					fillers = append(fillers, id)
				}
				return func() {
					for _, id := range fillers {
						h.unstaged(id, id, 1)
					}
				}
			},
			Restart: restart,
			Reboot: func(t *testing.T) {
				h.boot += "1"
				restart(t)
			},
		},
	})
	if left := h.files("disks"); len(left) > 0 {
		t.Errorf("disks left after the suite: %v", left)
	}
}
