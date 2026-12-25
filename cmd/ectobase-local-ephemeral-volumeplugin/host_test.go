// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	corev1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/core/v1alpha1"
	volumepluginv1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/volumeplugin/v1alpha1"
	"github.com/ectobase/ectobase/eri/socket"
	"github.com/ectobase/ectobase/eri/subject"
	"github.com/ectobase/ectobase/pkg/ocidisk/ocidisktest"

	"github.com/ectobase/ectobase-provider-local-ephemeral/internal/connection"
	"github.com/ectobase/ectobase-provider-local-ephemeral/internal/version"
	"github.com/ectobase/ectobase-provider-local-ephemeral/pkg/images"
)

// TestHost runs the whole plugin as a host does, in the directory that
// LOCAL_EPHEMERAL_TEST_DIR names, on XFS or btrfs: each kind of image is found, pulled from a
// registry and cloned, and what is written to the disk is gone with its attachment.
func TestHost(t *testing.T) {
	base := os.Getenv("LOCAL_EPHEMERAL_TEST_DIR")
	if base == "" {
		t.Skip("LOCAL_EPHEMERAL_TEST_DIR is not set")
	}
	dir, err := os.MkdirTemp(base, "host-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	reg, err := ocidisktest.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	const mib = 1 << 20
	raw := ocidisktest.Pattern(8*mib, 1)
	clear(raw[2*mib : 4*mib])
	all, err := reg.PushAll(t.Context(), "disks/host", raw)
	if err != nil {
		t.Fatal(err)
	}

	run, endpoint := t.TempDir(), "unix://"+filepath.Join(t.TempDir(), "plugin.sock")
	c, err := parseFlags([]string{"--endpoint=" + endpoint, "--dir=" + dir, "--run-dir=" + run, "--plain-http-registry=" + reg.Host})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- serve(ctx, c) }()
	defer func() {
		stop()
		if err := <-ended; err != nil {
			t.Error(err)
		}
	}()
	conn, err := socket.Dial(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	plugin := volumepluginv1alpha1.NewVolumePluginClient(conn)
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		t.Fatal(err)
	}

	registries := images.Registries{PlainHTTP: []string{reg.Host}}
	stage := func(name, reference string, epoch int64) string {
		t.Helper()
		i, err := registries.Resolve(t.Context(), reference, "")
		if err != nil {
			t.Fatal(err)
		}
		req := &volumepluginv1alpha1.StageRequest{VolumeId: name, AttachmentId: name + "-" + string(rune('0'+epoch)), Epoch: epoch, Mode: corev1alpha1.GrantMode_GRANT_MODE_ACTIVE,
			Connection: &corev1alpha1.VolumeConnection{Driver: version.Driver, Handle: name, Attributes: connection.Attributes{
				SizeBytes: 16 * mib, Reference: reference, Digest: i.Digest, ImageBytes: i.VirtualSizeBytes, PullBytes: i.PullBytes}.Map()},
			Host: &corev1alpha1.HostIncarnation{Name: "host", Uid: "host-uid", Generation: subject.NewGeneration(strings.TrimSpace(string(boot)))}}
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
			resp, err := plugin.Stage(t.Context(), req)
			if err == nil {
				return resp.GetDevice().GetBlockPath()
			}
			if status.Code(err) != codes.Unavailable || time.Now().After(deadline) {
				t.Fatal(err)
			}
		}
	}
	for n, f := range all {
		name := "vol-" + string(rune('a'+n))
		for epoch := int64(1); epoch <= 2; epoch++ {
			path := stage(name, f.Reference, epoch)
			got, err := os.ReadFile(path)
			if err != nil || len(got) != 16*mib || !bytes.Equal(got[:len(raw)], raw) || bytes.Trim(got[len(raw):], "\x00") != nil {
				t.Fatalf("%s, run %d: the disk has %d bytes, and not the content of the image (%v)", f.Name, epoch, len(got), err)
			}
			if err := os.WriteFile(path, bytes.Repeat([]byte("guest"), mib), 0); err != nil {
				t.Fatal(err)
			}
			unstage := &volumepluginv1alpha1.UnstageRequest{VolumeId: name, AttachmentId: name + "-" + string(rune('0'+epoch))}
			guest, err := os.OpenFile(path, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := plugin.Unstage(t.Context(), unstage); status.Code(err) != codes.Unavailable {
				t.Fatalf("Unstage of a disk that is open: %v, want Unavailable", err)
			}
			if err := guest.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := plugin.Unstage(t.Context(), unstage); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("the disk is there after Unstage (%v)", err)
			}
		}
	}
}
