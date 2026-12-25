// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package backend

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/api/equality"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/ectobase/ectobase/eri/eristatus"
	volumeruntimev1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/volumeruntime/v1alpha1"
	"github.com/ectobase/ectobase/pkg/ocidisk"

	"github.com/ectobase/ectobase-provider-local-ephemeral/api/v1alpha1"
)

// Images finds what a source names.
type Images interface {
	// Resolve reads the manifest that reference names, or digest if there is one. A
	// *ocidisk.SourceError is final. After any other error it is asked again. The user
	// gets the text of ocidisk.PublicError, the log the error.
	Resolve(ctx context.Context, reference, digest string) (v1alpha1.Image, error)
}

const (
	// resolveTimeout is how long one look for an image may take. It is below core's
	// timeout of a call.
	resolveTimeout = 15 * time.Second
	// resolveFor is how long a registry that does not answer is asked again before the
	// volume is Failed.
	resolveFor = 30 * time.Minute
)

// CreateVolume makes the record. With a source, the calls after the first one look for its
// image and pin what they find. No image is pulled here: each host pulls it for itself.
func (b *Backend) CreateVolume(ctx context.Context, req *volumeruntimev1alpha1.CreateVolumeRequest) (*volumeruntimev1alpha1.CreateVolumeResponse, error) {
	id, size := req.GetVolumeId(), req.GetSizeBytes()
	if size <= 0 {
		return nil, status.Errorf(codes.InvalidArgument, "size_bytes must be positive, got %d", size)
	}
	if req.GetEncryption() != nil {
		return nil, eristatus.Unsupported("volume %s: encryption at rest is not supported", id)
	}
	src, err := b.source(req.GetSource())
	if err != nil {
		return nil, err
	}
	var info *volumeruntimev1alpha1.VolumeInfo
	var look bool
	var created time.Time
	err = b.change(ctx, id, func(v *volume) error {
		spec := &v.obj.Spec
		if look = false; !v.exists() {
			spec.RequestedBytes, spec.SizeBytes, spec.Source, spec.State = size, size, src, v1alpha1.VolumeReady
			if src != nil {
				spec.State, spec.Message = v1alpha1.VolumeProvisioning, "looking for "+src.Reference
			}
			info = volumeInfo(v)
			return nil
		}
		if spec.RequestedBytes != size {
			return eristatus.Conflict("volume %s exists with size %d", id, spec.RequestedBytes)
		}
		if !equality.Semantic.DeepEqual(spec.Source, src) {
			return eristatus.Conflict("volume %s exists with another source", id)
		}
		info, look, created = volumeInfo(v), spec.State == v1alpha1.VolumeProvisioning, v.obj.CreationTimestamp.Time
		return nil
	})
	if err != nil || !look {
		return &volumeruntimev1alpha1.CreateVolumeResponse{Volume: info}, err
	}

	rctx, cancel := context.WithTimeout(ctx, resolveTimeout)
	defer cancel()
	image, rerr := b.images.Resolve(rctx, src.Reference, src.Digest)
	unused := ""
	if req.GetSource().GetOci().GetRegistryAuth() != nil {
		unused = " (the credentials given for the registry are not used: this provider takes only images that anybody may pull)"
	}
	if ctx.Err() != nil {
		return nil, status.FromContextError(ctx.Err()).Err()
	}
	if rerr != nil {
		log.FromContext(ctx).Info("the image of a volume was not found", "volume", id, "image", src.Reference, "error", rerr.Error())
	}
	err = b.change(ctx, id, func(v *volume) error {
		spec := &v.obj.Spec
		if !v.exists() || spec.State != v1alpha1.VolumeProvisioning || spec.RequestedBytes != size || !equality.Semantic.DeepEqual(spec.Source, src) {
			return status.Errorf(codes.Unavailable, "volume %s changed while its image was looked for", id)
		}
		var final *ocidisk.SourceError
		switch {
		case errors.As(rerr, &final):
			spec.State, spec.Reason, spec.Message = v1alpha1.VolumeFailed, final.Reason, ocidisk.PublicError(rerr)+unused
		case rerr != nil && time.Since(created) > resolveFor:
			spec.State, spec.Message = v1alpha1.VolumeFailed, "gave up after "+resolveFor.String()+": "+ocidisk.PublicError(rerr)+unused
		case rerr != nil:
			spec.Message = ocidisk.PublicError(rerr) + unused
		case image.VirtualSizeBytes > size:
			spec.State, spec.Reason = v1alpha1.VolumeFailed, eristatus.ReasonSourceTooLarge
			spec.Message = fmt.Sprintf("the disk in the image has %d bytes, more than the %d of the volume", image.VirtualSizeBytes, size)
		default:
			spec.State, spec.Message, spec.Image = v1alpha1.VolumeReady, "", &image
		}
		info = volumeInfo(v)
		return nil
	})
	return &volumeruntimev1alpha1.CreateVolumeResponse{Volume: info}, err
}

// source is the source of a request, nil without.
func (b *Backend) source(s *volumeruntimev1alpha1.VolumeSource) (*v1alpha1.Source, error) {
	switch oci := s.GetOci(); {
	case s == nil:
		return nil, nil
	case oci == nil || b.images == nil:
		return nil, eristatus.Unsupported("a volume source of this kind is not supported")
	case oci.GetReference() == "":
		return nil, status.Error(codes.InvalidArgument, "the OCI volume source needs a reference")
	default:
		// The credentials are not used: the hosts pull, and nobody may keep credentials
		// for them. They cannot be refused here, as they are no part of the source.
		return &v1alpha1.Source{Reference: oci.GetReference(), Digest: oci.GetDigest()}, nil
	}
}

func volumeInfo(v *volume) *volumeruntimev1alpha1.VolumeInfo {
	spec := v.obj.Spec
	return &volumeruntimev1alpha1.VolumeInfo{VolumeId: v.id, SizeBytes: spec.SizeBytes, Reason: spec.Reason, Message: spec.Message,
		State: map[v1alpha1.VolumeState]volumeruntimev1alpha1.VolumeState{
			v1alpha1.VolumeProvisioning: volumeruntimev1alpha1.VolumeState_VOLUME_STATE_PROVISIONING,
			v1alpha1.VolumeReady:        volumeruntimev1alpha1.VolumeState_VOLUME_STATE_READY,
			v1alpha1.VolumeFailed:       volumeruntimev1alpha1.VolumeState_VOLUME_STATE_FAILED,
		}[spec.State]}
}

// ExpandVolume changes the size of the disks that are made from now on. A disk that is
// there keeps its size.
func (b *Backend) ExpandVolume(ctx context.Context, req *volumeruntimev1alpha1.ExpandVolumeRequest) (*volumeruntimev1alpha1.ExpandVolumeResponse, error) {
	var info *volumeruntimev1alpha1.VolumeInfo
	err := b.change(ctx, req.GetVolumeId(), func(v *volume) error {
		if err := v.ready(); err != nil {
			return err
		}
		if req.GetSizeBytes() < v.obj.Spec.SizeBytes {
			return status.Errorf(codes.InvalidArgument, "volume %s has %d bytes and cannot shrink to %d", v.id, v.obj.Spec.SizeBytes, req.GetSizeBytes())
		}
		v.obj.Spec.SizeBytes = req.GetSizeBytes()
		info = volumeInfo(v)
		return nil
	})
	return &volumeruntimev1alpha1.ExpandVolumeResponse{Volume: info}, err
}

// DeleteVolume deletes the record.
func (b *Backend) DeleteVolume(ctx context.Context, req *volumeruntimev1alpha1.DeleteVolumeRequest) (*volumeruntimev1alpha1.DeleteVolumeResponse, error) {
	return &volumeruntimev1alpha1.DeleteVolumeResponse{}, b.change(ctx, req.GetVolumeId(), func(v *volume) error {
		if v.obj.ResourceVersion == "" {
			return nil
		}
		if err := v.epochs.Delete(); err != nil {
			return err
		}
		return errDelete
	})
}
