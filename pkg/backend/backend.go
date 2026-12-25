// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Package backend is the VolumeRuntime of local ephemeral disks. It has no disks and
// reaches no host: it keeps who may hold a volume, and what its disks are made of.
//
// Every run of a VM has a disk of its own, which the host's plugin makes when the run
// begins and deletes when it ends. No run ever gets the disk of another one. So who is
// fenced is excluded as soon as that is on record (VolumeRuntime.Fence): what it still
// writes, nobody else ever sees. That is why this package needs neither the address nor
// the word of a host, and why a volume cannot move with its content.
//
// All there is of a volume is its EphemeralVolumeRecord in an API server. A call reads it,
// judges by it and changes it in one write, conditional on the version it read. Nothing is
// kept in memory, so it does no harm if two processes serve at once, as at a change of
// the leader.
package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ectobase/ectobase/eri/capability"
	corev1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/core/v1alpha1"
	identityv1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/identity/v1alpha1"
	volumeruntimev1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/volumeruntime/v1alpha1"
	"github.com/ectobase/ectobase/eri/subject"

	"github.com/ectobase/ectobase-provider-local-ephemeral/api/v1alpha1"
	"github.com/ectobase/ectobase-provider-local-ephemeral/internal/identity"
	"github.com/ectobase/ectobase-provider-local-ephemeral/internal/version"
)

// Options configure a Backend.
type Options struct {
	// Client reaches the API server with the records. It must not read from a cache.
	Client client.Client
	// Namespace has the records.
	Namespace string
	// Images finds the images of the volumes. Without it volumes have no source.
	Images Images
}

// Backend is the VolumeRuntime.
type Backend struct {
	volumeruntimev1alpha1.UnimplementedVolumeRuntimeServer

	client    client.Client
	namespace string
	images    Images
	identity  *identity.Server
}

// New returns a Backend.
func New(o Options) *Backend {
	b := &Backend{client: o.Client, namespace: o.Namespace, images: o.Images}
	caps := map[string]string{capability.VolumeDrivers: version.Driver, capability.Delegation: "true"}
	if o.Images != nil {
		caps[capability.VolumeSources] = "oci-disk"
	}
	b.identity = identity.New(volumeruntimev1alpha1.VolumeRuntime_ServiceDesc.ServiceName, caps, b.reachable)
	return b
}

// NewClient returns a client for Options, of the API server of cfg.
func NewClient(cfg *rest.Config) (client.Client, error) {
	s := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(s); err != nil {
		return nil, err
	}
	cfg = rest.CopyConfig(cfg)
	// Core repeats its calls for each attachment at every resync, and each call reads the
	// record. The API server has its own limits (priority and fairness).
	cfg.QPS = -1
	return client.New(cfg, client.Options{Scheme: s})
}

// Register installs the Backend and its Identity on s.
func (b *Backend) Register(s *grpc.Server) {
	identityv1alpha1.RegisterIdentityServer(s, b.identity)
	volumeruntimev1alpha1.RegisterVolumeRuntimeServer(s, b)
}

// reachable reports whether the records can be read.
func (b *Backend) reachable(ctx context.Context) error {
	return b.client.List(ctx, &v1alpha1.EphemeralVolumeRecordList{}, client.InNamespace(b.namespace), client.Limit(1))
}

// AssessHosts says of every host that it can be used, while the records can be read. What
// a host itself lacks, a plugin or room for a disk, only its plugin knows.
func (b *Backend) AssessHosts(ctx context.Context, req *volumeruntimev1alpha1.AssessHostsRequest) (*volumeruntimev1alpha1.AssessHostsResponse, error) {
	err := b.reachable(ctx)
	resp := &volumeruntimev1alpha1.AssessHostsResponse{}
	for _, h := range req.GetHosts() {
		r := &corev1alpha1.HostReadiness{Host: h.GetHost(), Ready: err == nil, ExclusionGuarantee: true, FenceIntegrityHealthy: true}
		if err != nil {
			r.ReadyReason, r.Message = "ProviderUnavailable", "the provider's records cannot be read"
		}
		resp.Hosts = append(resp.Hosts, r)
	}
	return resp, nil
}

// volume is one volume's record during a call.
type volume struct {
	id  string
	obj *v1alpha1.EphemeralVolumeRecord
	// epochs is the volume's part that core's rules decide about.
	epochs *subject.Record
}

// exists reports whether the volume was created.
func (v *volume) exists() bool {
	return v.obj.ResourceVersion != "" && v.obj.Spec.State != v1alpha1.VolumeNotCreated
}

func (v *volume) notFound() error {
	return status.Errorf(codes.NotFound, "volume %s not found", v.id)
}

// ready is an error unless the volume can be used.
func (v *volume) ready() error {
	switch {
	case !v.exists():
		return v.notFound()
	case v.obj.Spec.State != v1alpha1.VolumeReady:
		return status.Errorf(codes.FailedPrecondition, "volume %s is %s, not Ready", v.id, v.obj.Spec.State)
	}
	return nil
}

// attachment returns the attachment id, nil if there is none.
func (v *volume) attachment(id string) *v1alpha1.Attachment {
	i := slices.IndexFunc(v.obj.Spec.Attachments, func(a v1alpha1.Attachment) bool { return a.ID == id })
	if i < 0 {
		return nil
	}
	return &v.obj.Spec.Attachments[i]
}

// load reads the record of volume id. One without a record is empty.
func (b *Backend) load(ctx context.Context, id string) (*volume, error) {
	if msgs := validation.IsDNS1123Subdomain(id); len(msgs) > 0 {
		return nil, status.Errorf(codes.InvalidArgument, "volume_id %q: %s", id, msgs[0])
	}
	v := &volume{id: id, obj: &v1alpha1.EphemeralVolumeRecord{}}
	err := b.client.Get(ctx, client.ObjectKey{Namespace: b.namespace, Name: id}, v.obj)
	if apierrors.IsNotFound(err) {
		v.obj = &v1alpha1.EphemeralVolumeRecord{ObjectMeta: metav1.ObjectMeta{Namespace: b.namespace, Name: id},
			Spec: v1alpha1.EphemeralVolumeRecordSpec{State: v1alpha1.VolumeNotCreated}}
	} else if err != nil {
		return nil, unavailable(id, err)
	}
	var st *subject.SubjectState
	if raw := v.obj.Spec.Subject; raw != nil {
		if err := json.Unmarshal(raw.Raw, &st); err != nil {
			return nil, status.Errorf(codes.Internal, "the record of volume %s cannot be read: %v", id, err)
		}
	}
	if v.epochs, err = subject.LoadWriterRecord(id, st); err != nil {
		return nil, status.Errorf(codes.Internal, "the record of volume %s cannot be used: %v", id, err)
	}
	return v, nil
}

// errDelete is what a change returns to have the record deleted.
var errDelete = errors.New("delete the record")

// change lets f judge and change the record of volume id, and stores what it changed. If
// somebody else changed the record meanwhile, it begins again: f may run several times. An
// error of f stores nothing.
func (b *Backend) change(ctx context.Context, id string, f func(*volume) error) error {
	err := retry.RetryOnConflict(conflictBackoff, func() error {
		v, err := b.load(ctx, id)
		if err != nil {
			return err
		}
		before := v.obj.DeepCopy()
		switch err := f(v); {
		case errors.Is(err, errDelete):
			return client.IgnoreNotFound(b.client.Delete(ctx, v.obj, client.Preconditions{UID: &v.obj.UID, ResourceVersion: &v.obj.ResourceVersion}))
		case err != nil:
			return err
		}
		if err := v.keep(); err != nil {
			return err
		}
		switch {
		case equality.Semantic.DeepEqual(before.Spec, v.obj.Spec):
			return nil
		case v.obj.ResourceVersion == "":
			err = b.client.Create(ctx, v.obj)
			if apierrors.IsAlreadyExists(err) {
				err = apierrors.NewConflict(v1alpha1.GroupVersion.WithResource("ephemeralvolumerecords").GroupResource(), id, err)
			}
			return err
		}
		return b.client.Update(ctx, v.obj)
	})
	return unavailable(id, err)
}

// conflictBackoff is for writes that meet: the two calls of one volume that central and
// its cell make at once, say.
var conflictBackoff = wait.Backoff{Duration: 10 * time.Millisecond, Factor: 2, Jitter: 0.5, Steps: 6}

// keep puts the epochs into the record, and drops what they answer by themselves: a
// released attachment whose epoch is over is refused for its epoch, whoever asks.
// Without that a record would grow with every run of its VM.
func (v *volume) keep() error {
	st := v.epochs.State()
	if st == nil {
		return nil
	}
	over := func(epoch int64) bool { return epoch <= st.FencedUpTo || epoch < st.Active }
	v.obj.Spec.Attachments = slices.DeleteFunc(v.obj.Spec.Attachments, func(a v1alpha1.Attachment) bool {
		if _, held := st.Holders[a.ID]; held || !over(a.Epoch) {
			return false
		}
		st.ReleasedIDs = slices.DeleteFunc(st.ReleasedIDs, func(id string) bool { return id == a.ID })
		return true
	})
	st.ReleasedTargets = slices.DeleteFunc(st.ReleasedTargets, over)
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if old := v.obj.Spec.Subject; old != nil && sameJSON(old.Raw, raw) {
		return nil
	}
	v.obj.Spec.Subject = &runtime.RawExtension{Raw: raw}
	return nil
}

// sameJSON reports whether a and b say the same: an API server gives JSON back with its
// keys in another order.
func sameJSON(a, b []byte) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && equality.Semantic.DeepEqual(x, y)
}

// unavailable is err for the caller: an answer of this package as it is, and anything the
// API server or the way there made as Unavailable, which a repeat resolves.
func unavailable(id string, err error) error {
	if err == nil {
		return nil
	}
	if _, ours := status.FromError(err); ours {
		return err
	}
	return status.Error(codes.Unavailable, fmt.Sprintf("the record of volume %s: %v", id, err))
}
