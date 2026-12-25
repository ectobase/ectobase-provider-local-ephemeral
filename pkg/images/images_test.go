// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package images

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ectobase/ectobase/eri/eristatus"
	"github.com/ectobase/ectobase/pkg/ocidisk"
	"github.com/ectobase/ectobase/pkg/ocidisk/ocidisktest"
	"github.com/ectobase/ectobase/pkg/ocidisk/qcow2"
)

const mib = 1 << 20

var registry *ocidisktest.Registry

func TestMain(m *testing.M) {
	var err error
	if registry, err = ocidisktest.Start(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	registry.Close()
	os.Exit(code)
}

func puller() *Puller {
	return &Puller{Registries: Registries{PlainHTTP: []string{registry.Host}}, Tools: qcow2.Tools{QemuImg: "qemu-img", Prlimit: "prlimit"}}
}

// pull pulls an image into a new file, whose content it returns, and checks that never
// more than bytes were written.
func pull(t *testing.T, p *Puller, reference, digest string, bytes int64) ([]byte, error) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(t.TempDir(), "image.raw.part"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	perr := p.Pull(t.Context(), reference, digest, bytes, f, t.TempDir())
	got, err := os.ReadFile(f.Name())
	if err != nil || int64(len(got)) > bytes {
		t.Fatalf("the file has %d bytes, more than %d (%v)", len(got), bytes, err)
	}
	return got, perr
}

func push(t *testing.T, a ocidisktest.Artifact) (reference, digest string) {
	t.Helper()
	p, err := registry.Push(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	return p.Reference, p.Descriptor.Digest.String()
}

func TestResolveAndPull(t *testing.T) {
	raw := ocidisktest.Pattern(2*mib, 1)
	clear(raw[mib:]) // a hole, and at the end: the file has to have its whole size
	all, err := registry.PushAll(t.Context(), "disks/all", raw)
	if err != nil {
		t.Fatal(err)
	}
	p := puller()
	for _, f := range all {
		i, err := p.Resolve(t.Context(), f.Reference, "")
		if err != nil {
			t.Fatalf("%s: %v", f.Name, err)
		}
		if i.Digest != f.Digest || i.VirtualSizeBytes != 2*mib {
			t.Errorf("%s: found %+v, want digest %s", f.Name, i, f.Digest)
		}
		if extra := i.PullBytes - i.VirtualSizeBytes; (extra > 0) != strings.HasPrefix(f.Name, "qcow2") {
			t.Errorf("%s: the pull needs %d bytes besides the disk", f.Name, extra)
		}
		if got, err := pull(t, p, f.Reference, i.Digest, i.VirtualSizeBytes); err != nil || !bytes.Equal(got, raw) {
			t.Errorf("%s: %v, or another content", f.Name, err)
		}
	}
}

// A tag that moved after the volume was made does not change its disks.
func TestPullIsOfTheDigest(t *testing.T) {
	first := ocidisktest.Pattern(mib, 2)
	f, err := registry.PushDisk(t.Context(), "disks/moved", first, "raw", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := registry.PushDisk(t.Context(), "disks/moved", ocidisktest.Pattern(mib, 3), "raw", ""); err != nil {
		t.Fatal(err)
	}
	if got, err := pull(t, puller(), f.Reference, f.Digest, mib); err != nil || !bytes.Equal(got, first) {
		t.Fatalf("%v, or not the content of the digest", err)
	}
}

func TestBadImages(t *testing.T) {
	const layer = ocidisktest.ArtifactType + ".raw"
	long := ocidisktest.Artifact{Repository: "disks/long", Tag: "1", LayerMediaType: layer, Layer: ocidisktest.Pattern(3*mib, 4), VirtualSize: mib}
	short := ocidisktest.Artifact{Repository: "disks/short", Tag: "1", LayerMediaType: layer, Layer: ocidisktest.Pattern(mib/2, 5), VirtualSize: mib}
	backed, err := ocidisktest.QCOW2Backed(t.Context(), "/etc/passwd", mib)
	if err != nil {
		t.Fatal(err)
	}
	host := ocidisktest.Artifact{Repository: "disks/backed", Tag: "1", LayerMediaType: ocidisktest.ArtifactType + ".qcow2", Layer: backed, VirtualSize: mib}
	for name, c := range map[string]struct {
		a    ocidisktest.Artifact
		want string
	}{
		"longer than it says":  {long, "longer than its annotated"},
		"shorter than it says": {short, "its annotation says"},
		"with a backing file":  {host, "has a backing file"},
	} {
		t.Run(name, func(t *testing.T) {
			reference, digest := push(t, c.a)
			_, err := pull(t, puller(), reference, digest, mib)
			var se *ocidisk.SourceError
			if !errors.As(err, &se) || se.Reason != eristatus.ReasonSourceInvalid || !strings.Contains(ocidisk.PublicError(err), c.want) {
				t.Fatalf("got %v, want SOURCE_INVALID that says %q", err, c.want)
			}
		})
	}
	t.Run("with another size than on record", func(t *testing.T) {
		reference, digest := push(t, short)
		if got, err := pull(t, puller(), reference, digest, mib/4); err == nil || len(got) > 0 {
			t.Fatalf("%d bytes written, %v", len(got), err)
		}
	})
	t.Run("with a layer beyond its disk", func(t *testing.T) {
		huge := int(ocidisk.MaxLayer(mib)) + 1
		reference, _ := push(t, ocidisktest.Artifact{Repository: "disks/huge", Tag: "1", LayerMediaType: layer + "+zstd", Layer: ocidisktest.ZstdSkippable(huge), VirtualSize: mib})
		_, err := puller().Resolve(t.Context(), reference, "")
		var se *ocidisk.SourceError
		if !errors.As(err, &se) || se.Reason != eristatus.ReasonSourceTooLarge {
			t.Fatalf("got %v, want SOURCE_TOO_LARGE", err)
		}
	})
}

// A pull that stands still ends by itself, and so does a look for an image. Neither is the
// image's fault.
func TestStandstill(t *testing.T) {
	f, err := registry.PushDisk(t.Context(), "disks/still", ocidisktest.Pattern(mib, 6), "raw", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { registry.Intercept(nil) })
	p := puller()
	p.idle = 300 * time.Millisecond
	check := func(what string, err error) {
		t.Helper()
		var se *ocidisk.SourceError
		if err == nil || errors.As(err, &se) || strings.Contains(ocidisk.PublicError(err), registry.Host) {
			t.Errorf("%s: %v, want an error that is not the image's and names no host", what, err)
		}
	}
	release := make(chan struct{})
	defer close(release)
	registry.Intercept(ocidisktest.StallBlobsAfter(mib/2, make(chan struct{}, 1), release))
	_, err = pull(t, p, f.Reference, f.Digest, mib)
	if check("a pull", err); !errors.Is(err, ocidisk.ErrStalled) {
		t.Errorf("a pull that stands still: %v, want ErrStalled", err)
	}
	registry.Intercept(ocidisktest.HangManifests)
	_, err = p.Resolve(t.Context(), f.Reference, "")
	check("a look", err)
}

func TestAllowedRegistries(t *testing.T) {
	p := puller()
	p.Allowed = []string{"registry.example"}
	_, err := p.Resolve(t.Context(), registry.Host+"/disks/all:raw", "")
	if !errors.Is(err, ocidisk.ErrNotAllowed) {
		t.Fatalf("got %v, want ErrNotAllowed", err)
	}
}
