// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Package images gets the images of local ephemeral disks from their registries: the
// backend finds them (Registries.Resolve), and each host pulls them (Puller.Pull). They
// are ectobase's OCI disk artifacts, of core's pkg/ocidisk.
//
// A user names the image, so all of it is hostile: where the reference leads, what is
// answered, and the disk. The errors are for ocidisk.PublicError, and its text only is for
// the user.
package images

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/ectobase/ectobase/pkg/ocidisk"
	"github.com/ectobase/ectobase/pkg/ocidisk/qcow2"

	"github.com/ectobase/ectobase-provider-local-ephemeral/api/v1alpha1"
)

// A pull has no limit as a whole, but ends when it makes no progress: after idle without a
// byte, or with less than minThroughput over a minute, its first one apart.
const (
	idle          = 2 * time.Minute
	minThroughput = 1 << 20 // bytes per second
)

// Registries are what may be reached.
type Registries struct {
	// Allowed are the only hosts to reach, each a host (any port) or host:port. None: every
	// host.
	Allowed []string
	// PlainHTTP are the registries (host:port) without TLS.
	PlainHTTP []string

	// idle replaces the constant in tests.
	idle time.Duration
}

// BindFlags adds the flags of r to fs.
func (r *Registries) BindFlags(fs *flag.FlagSet) {
	add := func(to *[]string) func(string) error {
		return func(v string) error { *to = append(*to, v); return nil }
	}
	fs.Func("allowed-registry", "A host (any port) or host:port that may be reached for an image: the registries, their token services and blob stores; repeatable. None: every host (filter the egress then, as a user names the image).", add(&r.Allowed))
	fs.Func("plain-http-registry", "A registry (host:port) reached over plain HTTP; repeatable.", add(&r.PlainHTTP))
}

func (r *Registries) idleTimeout() time.Duration {
	if r.idle > 0 {
		return r.idle
	}
	return idle
}

// Resolve reads the manifest of an image. An *ocidisk.SourceError is final; after any other
// error the next look may find it.
func (r *Registries) Resolve(ctx context.Context, reference, digest string) (v1alpha1.Image, error) {
	art, err := r.resolve(ctx, reference, digest)
	if err != nil {
		return v1alpha1.Image{}, err
	}
	i := v1alpha1.Image{Digest: art.Resolved.Digest.String(), VirtualSizeBytes: art.VirtualSize, PullBytes: art.VirtualSize}
	if art.Format == ocidisk.FormatQCOW2 {
		// The qcow2 is on the host too until it is converted. What a compressed one takes
		// is not known before.
		if art.Compression == ocidisk.CompressionNone {
			i.PullBytes += art.Layer.Size
		} else {
			i.PullBytes += ocidisk.MaxQCOW2(art.VirtualSize)
		}
	}
	return i, nil
}

func (r *Registries) resolve(ctx context.Context, reference, digest string) (*ocidisk.Artifact, error) {
	ctx, cancel := context.WithTimeout(ctx, r.idleTimeout())
	defer cancel()
	art, err := ocidisk.Resolve(ctx, reference, digest, ocidisk.Options{PlainHTTP: r.PlainHTTP, AllowedHosts: r.Allowed,
		IdleTimeout: r.idleTimeout(), MinThroughput: minThroughput, ThroughputGrace: time.Minute})
	switch {
	case err != nil && ctx.Err() != nil:
		return nil, errors.New("the registry did not answer in time")
	case err != nil:
		return nil, ocidisk.SourceFailure(err)
	}
	// It is read up to the size that its manifest says.
	if limit := ocidisk.MaxLayer(art.VirtualSize); art.Layer.Size > limit {
		return nil, ocidisk.TooLarge("the layer is more than %d bytes, more than a disk of %d bytes can take", limit, art.VirtualSize)
	}
	return art, nil
}

// Puller pulls images on a host.
type Puller struct {
	Registries
	Tools qcow2.Tools
}

// Pull writes the raw disk of an image to the empty file to. digest is the one that Resolve
// found, and bytes the size of the disk: no more is ever written. scratch is an empty
// directory for a qcow2 on its way.
func (p *Puller) Pull(ctx context.Context, reference, digest string, bytes int64, to *os.File, scratch string) error {
	art, err := p.resolve(ctx, reference, digest)
	if err != nil {
		return err
	}
	if art.VirtualSize != bytes {
		return ocidisk.Invalid("the disk has %d bytes, and not the %d that the volume has on record", art.VirtualSize, bytes)
	}
	layer, err := art.Open(ctx)
	if err != nil {
		return ocidisk.SourceFailure(err)
	}
	defer func() { _ = layer.Close() }()
	disk := ocidisk.SourceReader(layer)
	if art.Format == ocidisk.FormatQCOW2 {
		d, err := p.Tools.Open(ctx, disk, scratch, bytes, bytes)
		if err != nil {
			return err
		}
		return d.Convert(ctx, qcow2.File(to))
	}
	if err := to.Truncate(bytes); err != nil {
		return fmt.Errorf("making room for the image: %w", err)
	}
	return ocidisk.WriteRaw(to, disk, bytes)
}
