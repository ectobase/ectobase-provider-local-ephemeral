// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package backend

import (
	"context"
	"math"
	"strconv"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/ectobase/ectobase/eri/eristatus"
	corev1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/core/v1alpha1"
	volumeruntimev1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/volumeruntime/v1alpha1"
	"github.com/ectobase/ectobase/eri/subject"

	"github.com/ectobase/ectobase-provider-local-ephemeral/api/v1alpha1"
	"github.com/ectobase/ectobase-provider-local-ephemeral/internal/version"
)

// The attributes of a connection: what the host's plugin makes the disk of.
const (
	AttributeSize      = "sizeBytes"
	AttributeReference = "imageReference"
	AttributeDigest    = "imageDigest"
)

// Delegate gives a cell a range of the volume's epochs.
func (b *Backend) Delegate(ctx context.Context, req *volumeruntimev1alpha1.DelegateRequest) (*volumeruntimev1alpha1.DelegateResponse, error) {
	if err := subject.ValidateDelegation(req.GetDelegation(), math.MaxInt64); err != nil {
		return nil, err
	}
	return &volumeruntimev1alpha1.DelegateResponse{}, b.change(ctx, req.GetVolumeId(), func(v *volume) error {
		if err := v.ready(); err != nil {
			return err
		}
		return v.epochs.Delegate(req.GetDelegation())
	})
}

// Publish makes an attachment a holder, and says what its disk is made of.
func (b *Backend) Publish(ctx context.Context, req *volumeruntimev1alpha1.PublishRequest) (*volumeruntimev1alpha1.PublishResponse, error) {
	if req.GetAttachmentId() == "" {
		return nil, status.Error(codes.InvalidArgument, "Publish needs an attachment_id")
	}
	if _, err := mode(req.GetMode()); err != nil {
		return nil, err
	}
	resp := &volumeruntimev1alpha1.PublishResponse{}
	return resp, b.change(ctx, req.GetVolumeId(), func(v *volume) error {
		if v.exists() {
			if err := v.epochs.CheckDelegation(req); err != nil {
				return err
			}
		}
		if err := v.ready(); err != nil {
			return err
		}
		if err := v.epochs.Acquire(req); err != nil {
			return err
		}
		a := v.attachment(req.GetAttachmentId())
		if a == nil {
			v.obj.Spec.Attachments = append(v.obj.Spec.Attachments, v1alpha1.Attachment{ID: req.GetAttachmentId(), Epoch: req.GetEpoch(),
				ReadOnly: req.GetReadOnly(), SizeBytes: v.obj.Spec.SizeBytes})
			a = v.attachment(req.GetAttachmentId())
		}
		if a.ReadOnly != req.GetReadOnly() {
			return eristatus.Conflict("attachment %s is published with read_only %v", a.ID, a.ReadOnly)
		}
		resp.Connection = &corev1alpha1.VolumeConnection{Driver: version.Driver, Handle: v.id,
			Attributes: map[string]string{AttributeSize: strconv.FormatInt(a.SizeBytes, 10)}}
		if i := v.obj.Spec.Image; i != nil {
			resp.Connection.Attributes[AttributeReference] = v.obj.Spec.Source.Reference
			resp.Connection.Attributes[AttributeDigest] = i.Digest
		}
		return nil
	})
}

// AuthorizeHost records the host an attachment is bound to. There is no credential, as
// there is nothing on another host that one could open.
func (b *Backend) AuthorizeHost(ctx context.Context, req *volumeruntimev1alpha1.AuthorizeHostRequest) (*volumeruntimev1alpha1.AuthorizeHostResponse, error) {
	id := req.GetAttachmentId()
	if id == "" || req.GetHost().GetName() == "" || req.GetHost().GetUid() == "" || req.GetCellUid() == "" || req.GetInstanceUid() == "" ||
		req.GetMachineEpoch() < 1 || req.GetBindingRevision() < 1 {
		return nil, status.Error(codes.InvalidArgument, "AuthorizeHost needs an attachment_id, a host with its name and uid, a cell_uid, an instance_uid, a machine_epoch and a binding_revision")
	}
	want, err := mode(req.GetMode())
	if err != nil {
		return nil, err
	}
	next := v1alpha1.Binding{Revision: req.GetBindingRevision(), HostName: req.GetHost().GetName(), HostUID: req.GetHost().GetUid(),
		CellUID: req.GetCellUid(), InstanceUID: req.GetInstanceUid(), MachineEpoch: req.GetMachineEpoch()}
	return &volumeruntimev1alpha1.AuthorizeHostResponse{}, b.change(ctx, req.GetVolumeId(), func(v *volume) error {
		if v.exists() {
			if err := v.epochs.CheckDelegation(req); err != nil {
				return err
			}
		}
		a := v.attachment(id)
		if a == nil && (!v.exists() || req.GetDelegation() == nil) {
			return status.Errorf(codes.NotFound, "attachment %s is not published", id)
		}
		// A cell hears why its attachment is not there.
		if err := v.epochs.Authorize(req); err != nil {
			return err
		}
		if a == nil {
			return status.Errorf(codes.NotFound, "attachment %s is not published", id)
		}
		if old := a.Binding; old != nil {
			switch {
			case next.Revision < old.Revision:
				return staleRevision(id, old.Revision, next.Revision)
			case next.Revision == old.Revision && (*old != next || a.ReadOnly != req.GetReadOnly()):
				return eristatus.New(codes.FailedPrecondition, eristatus.ReasonBindingRevisionConflict, "attachment %s has another binding at revision %d", id, old.Revision)
			}
		}
		if a.ReadOnly != req.GetReadOnly() {
			return eristatus.Conflict("attachment %s is published with read_only %v", id, a.ReadOnly)
		}
		if held := v.epochs.State().Holders[id].Mode; held != want {
			return eristatus.ModeConflict("attachment %s is held as %v", id, held)
		}
		a.Binding = &next
		return nil
	})
}

func staleRevision(id string, have, got int64) error {
	return eristatus.New(codes.FailedPrecondition, eristatus.ReasonStaleBindingRevision, "attachment %s is bound at revision %d, not %d", id, have, got)
}

// Unpublish releases an attachment. It needs no word of its host, whatever became of the
// disk there: nobody else ever gets that disk.
func (b *Backend) Unpublish(ctx context.Context, req *volumeruntimev1alpha1.UnpublishRequest) (*volumeruntimev1alpha1.UnpublishResponse, error) {
	if req.GetAttachmentId() == "" {
		return nil, status.Error(codes.InvalidArgument, "Unpublish needs an attachment_id")
	}
	resp := &volumeruntimev1alpha1.UnpublishResponse{}
	return resp, b.change(ctx, req.GetVolumeId(), func(v *volume) error {
		if !v.exists() && (req.GetDelegation() != nil || req.GetEndsDelegation() != nil) {
			return v.notFound()
		}
		if _, err := v.epochs.Release(req); err != nil {
			return err
		}
		if st := v.epochs.State(); st != nil {
			resp.Fenced = req.GetEpoch() <= st.FencedUpTo
		}
		return nil
	})
}

// Promote makes a migration target the holder. Core does not ask for it, as the provider
// does not offer the handover of a writer: the disk of the target has not the content of
// the source's. The rules for it are core's all the same.
func (b *Backend) Promote(ctx context.Context, req *volumeruntimev1alpha1.PromoteRequest) (*volumeruntimev1alpha1.PromoteResponse, error) {
	id := req.GetAttachmentId()
	resp := &volumeruntimev1alpha1.PromoteResponse{}
	return resp, b.change(ctx, req.GetVolumeId(), func(v *volume) error {
		if v.exists() {
			if err := v.epochs.CheckDelegation(req); err != nil {
				return err
			}
		}
		a := v.attachment(id)
		if a == nil {
			// Its entry is dropped once its epoch is over (keep), and the epochs still say so.
			switch err := v.epochs.Promote(req); eristatus.Reason(err) {
			case eristatus.ReasonStaleEpoch, eristatus.ReasonFenced:
				return err
			}
			return status.Errorf(codes.NotFound, "attachment %s is not published for volume %s", id, v.id)
		}
		if a.Epoch != req.GetEpoch() {
			return eristatus.Conflict("attachment %s is published at epoch %d", id, a.Epoch)
		}
		// Of two reasons to refuse, the holder in its way is the last: whoever hears of it
		// ends it.
		err := v.epochs.Promote(req)
		if err != nil && eristatus.Reason(err) != eristatus.ReasonReleaseRequired {
			return err
		}
		if _, held := v.epochs.State().Holders[id]; held {
			switch on := a.Binding; {
			case on != nil && req.GetBindingRevision() < on.Revision:
				return staleRevision(id, on.Revision, req.GetBindingRevision())
			case on == nil || req.GetBindingRevision() != on.Revision || req.GetHost().GetName() != on.HostName || req.GetHost().GetUid() != on.HostUID:
				return eristatus.New(codes.FailedPrecondition, eristatus.ReasonHostNotAuthorized, "attachment %s is not authorized on this host at revision %d", id, req.GetBindingRevision())
			}
		}
		if err != nil {
			return err
		}
		resp.PreviousWriter = v.epochs.PreviousWriter(a.Epoch)
		return nil
	})
}

// Fence cuts off every attachment up to an epoch. That is in effect once it is on record:
// see the package.
func (b *Backend) Fence(ctx context.Context, req *volumeruntimev1alpha1.FenceRequest) (*volumeruntimev1alpha1.FenceResponse, error) {
	return &volumeruntimev1alpha1.FenceResponse{}, b.change(ctx, req.GetVolumeId(), func(v *volume) error {
		if !v.exists() {
			return v.notFound()
		}
		_, err := v.epochs.Fence(req)
		return err
	})
}

// Unfence ends nothing, as no Fence is about an address. It says who may call.
func (b *Backend) Unfence(ctx context.Context, req *volumeruntimev1alpha1.UnfenceRequest) (*volumeruntimev1alpha1.UnfenceResponse, error) {
	return &volumeruntimev1alpha1.UnfenceResponse{}, b.change(ctx, req.GetVolumeId(), func(v *volume) error {
		if !v.exists() && req.GetDelegation() != nil {
			return v.notFound()
		}
		_, err := v.epochs.Unfence(req)
		return err
	})
}

func mode(m corev1alpha1.GrantMode) (subject.Mode, error) {
	switch m {
	case corev1alpha1.GrantMode_GRANT_MODE_ACTIVE:
		return subject.Active, nil
	case corev1alpha1.GrantMode_GRANT_MODE_MIGRATION_TARGET:
		return subject.MigrationTarget, nil
	}
	return 0, status.Errorf(codes.InvalidArgument, "grant mode %v is not allowed", m)
}
