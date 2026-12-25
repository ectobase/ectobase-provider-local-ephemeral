// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package hostplugin

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	corev1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/core/v1alpha1"
	volumepluginv1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/volumeplugin/v1alpha1"
	"github.com/ectobase/ectobase/eri/subject"

	"github.com/ectobase/ectobase-provider-local-ephemeral/internal/connection"
	"github.com/ectobase/ectobase-provider-local-ephemeral/internal/version"
)

const (
	mib       = 1 << 20
	diskBytes = 2 * mib
	content   = "what the image has"
)

// copyClone stands for the clone on a file system that has none: the same content, and
// apart from then on. TestClone tests the real one where there is one.
func copyClone(dst, src *os.File) error {
	_, err := io.Copy(dst, src)
	return err
}

// puller has every image, of mib bytes. It waits for hold, and then fails with err.
type puller struct {
	hold  chan struct{}
	err   error
	pulls int
}

func (p *puller) Pull(ctx context.Context, _, _ string, _ int64, to *os.File, _ string) error {
	p.pulls++
	if p.hold != nil {
		select {
		case <-p.hold:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if p.err != nil {
		return p.err
	}
	if _, err := to.WriteString(content); err != nil {
		return err
	}
	return to.Truncate(mib)
}

// host is a host with the plugin. Its file system survives a reboot, as a real one does.
type host struct {
	t    *testing.T
	opts Options
	boot string
	p    *Plugin
}

func newHost(t *testing.T, capacity int64) *host {
	t.Helper()
	h := &host{t: t, boot: "boot-1"}
	h.opts = Options{Dir: filepath.Join(t.TempDir(), "local-ephemeral"), RunDir: t.TempDir(), Capacity: capacity, DiskGID: os.Getgid(), Puller: &puller{},
		Log: slog.New(slog.DiscardHandler), clone: copyClone, bootID: func() (string, error) { return h.boot, nil }}
	h.start()
	t.Cleanup(func() { h.p.Close() })
	return h
}

// start starts the plugin, again if there is one.
func (h *host) start() {
	h.t.Helper()
	if h.p != nil {
		h.p.Close()
	}
	var err error
	if h.p, err = New(h.opts); err != nil {
		h.t.Fatal(err)
	}
}

func (h *host) reboot() {
	h.t.Helper()
	h.boot += "1"
	h.start()
}

// request asks for a disk of diskBytes, of the image with this digest, or a blank one.
func (h *host) request(volume, att string, epoch int64, digest string) *volumepluginv1alpha1.StageRequest {
	a := connection.Attributes{SizeBytes: diskBytes}
	if digest != "" {
		a.Reference, a.Digest, a.ImageBytes, a.PullBytes = "registry.example/disk", digest, mib, mib
	}
	return &volumepluginv1alpha1.StageRequest{VolumeId: volume, AttachmentId: att, Epoch: epoch, Mode: corev1alpha1.GrantMode_GRANT_MODE_ACTIVE,
		Connection: &corev1alpha1.VolumeConnection{Driver: version.Driver, Handle: volume, Attributes: a.Map()},
		Host:       &corev1alpha1.HostIncarnation{Name: "host", Uid: "host-uid", Generation: subject.NewGeneration(h.boot)}}
}

// stage stages req, and waits while its image is pulled.
func (h *host) stage(req *volumepluginv1alpha1.StageRequest) (string, error) {
	for {
		resp, err := h.p.Stage(h.t.Context(), req)
		if status.Code(err) == codes.Unavailable && strings.HasPrefix(status.Convert(err).Message(), "the host is pulling") {
			time.Sleep(time.Millisecond)
			continue
		}
		return resp.GetDevice().GetBlockPath(), err
	}
}

func (h *host) staged(volume, att string, epoch int64, digest string) string {
	h.t.Helper()
	path, err := h.stage(h.request(volume, att, epoch, digest))
	if err != nil {
		h.t.Fatal(err)
	}
	return path
}

func (h *host) unstage(volume, att string, epoch int64) error {
	_, err := h.p.Unstage(h.t.Context(), &volumepluginv1alpha1.UnstageRequest{VolumeId: volume, AttachmentId: att, Epoch: epoch})
	return err
}

func (h *host) unstaged(volume, att string, epoch int64) {
	h.t.Helper()
	if err := h.unstage(volume, att, epoch); err != nil {
		h.t.Fatal(err)
	}
}

// files are the names in the host's directory dir.
func (h *host) files(dir string) (names []string) {
	h.t.Helper()
	entries, err := os.ReadDir(filepath.Join(h.opts.Dir, dir))
	if err != nil {
		h.t.Fatal(err)
	}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

var serial int

// next is a name that no other call returned.
func next() string { serial++; return fmt.Sprint(serial) }
