// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package backend_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	corev1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/core/v1alpha1"
	volumeruntimev1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/volumeruntime/v1alpha1"

	"github.com/ectobase/ectobase-provider-local-ephemeral/api/v1alpha1"
	"github.com/ectobase/ectobase-provider-local-ephemeral/internal/kubetest"
	"github.com/ectobase/ectobase-provider-local-ephemeral/pkg/backend"
)

const vol = "vol-1"

// cell is the cell that create gives the volume to, for its epochs from 101 on.
var cell = &corev1alpha1.DelegationRef{AssignmentUid: "assignment", CellUid: "cell"}

func attachment(epoch int64) string { return fmt.Sprintf("base.%d", epoch) }

// publish is the cell's Publish at epoch.
func publish(epoch int64) *volumeruntimev1alpha1.PublishRequest {
	return &volumeruntimev1alpha1.PublishRequest{VolumeId: vol, AttachmentId: attachment(epoch), Epoch: epoch, Mode: corev1alpha1.GrantMode_GRANT_MODE_ACTIVE, Delegation: cell}
}

func create(t *testing.T, b *backend.Backend) {
	t.Helper()
	if _, err := b.CreateVolume(t.Context(), &volumeruntimev1alpha1.CreateVolumeRequest{VolumeId: vol, SizeBytes: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Delegate(t.Context(), &volumeruntimev1alpha1.DelegateRequest{VolumeId: vol, Delegation: &corev1alpha1.Delegation{
		AssignmentUid: cell.AssignmentUid, CellUid: cell.CellUid, BaseAttachmentId: "base", BaseEpoch: 100, UpToEpoch: 1000}}); err != nil {
		t.Fatal(err)
	}
}

func record(t *testing.T, c client.Client) *v1alpha1.EphemeralVolumeRecord {
	t.Helper()
	r := &v1alpha1.EphemeralVolumeRecord{}
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: "records", Name: vol}, r); err != nil {
		t.Fatal(err)
	}
	return r
}

// Two processes serve at once, as at a change of the leader: of two runs that want the
// volume, one gets it.
func TestTwoBackendsAdmitOneHolder(t *testing.T) {
	c := inMemory(t)
	bs := []*backend.Backend{backend.New(backend.Options{Client: c, Namespace: "records"}), backend.New(backend.Options{Client: c, Namespace: "records"})}
	create(t, bs[0])
	for epoch := int64(101); epoch <= 140; epoch += 2 {
		var got atomic.Int32
		var wg sync.WaitGroup
		for i, b := range bs {
			wg.Go(func() {
				if _, err := b.Publish(t.Context(), publish(epoch+int64(i))); err == nil {
					got.Add(1)
				}
			})
		}
		wg.Wait()
		if got.Load() != 1 {
			t.Fatalf("epochs %d and %d: %d attachments hold the volume, want 1", epoch, epoch+1, got.Load())
		}
		if _, err := bs[0].Fence(t.Context(), &volumeruntimev1alpha1.FenceRequest{VolumeId: vol, UpToEpoch: epoch + 1, Delegation: cell}); err != nil {
			t.Fatal(err)
		}
	}
}

// A record keeps nothing of the runs that are over, and a call that repeats writes nothing.
func TestRecordStaysSmall(t *testing.T) {
	var writes atomic.Int32
	c := fake.NewClientBuilder().WithScheme(kubetest.Scheme()).WithInterceptorFuncs(interceptor.Funcs{
		Update: func(ctx context.Context, w client.WithWatch, o client.Object, opts ...client.UpdateOption) error {
			writes.Add(1)
			return w.Update(ctx, o, opts...)
		}}).Build()
	b := backend.New(backend.Options{Client: c, Namespace: "records"})
	create(t, b)
	size := func() int { r := record(t, c); return len(r.Spec.Subject.Raw) + 200*len(r.Spec.Attachments) }
	run := func(epoch int64) {
		t.Helper()
		for range 2 {
			before := writes.Load()
			if _, err := b.Publish(t.Context(), publish(epoch)); err != nil {
				t.Fatal(err)
			}
			if _, err := b.AuthorizeHost(t.Context(), &volumeruntimev1alpha1.AuthorizeHostRequest{VolumeId: vol, AttachmentId: attachment(epoch), Epoch: epoch, Mode: corev1alpha1.GrantMode_GRANT_MODE_ACTIVE,
				Host: &corev1alpha1.HostIncarnation{Name: "host", Uid: "host-uid"}, CellUid: cell.CellUid, InstanceUid: "instance", MachineEpoch: epoch, BindingRevision: 1, Delegation: cell}); err != nil {
				t.Fatal(err)
			}
			if n := writes.Load() - before; n != 2 && n != 0 {
				t.Fatalf("epoch %d: %d writes, want 2 and then none", epoch, n)
			}
		}
		before := writes.Load()
		if _, err := b.Publish(t.Context(), publish(epoch)); err != nil || writes.Load() != before {
			t.Fatalf("a repeated Publish: %v, %d writes", err, writes.Load()-before)
		}
		if _, err := b.Unpublish(t.Context(), &volumeruntimev1alpha1.UnpublishRequest{VolumeId: vol, AttachmentId: attachment(epoch), Epoch: epoch, Delegation: cell}); err != nil {
			t.Fatal(err)
		}
	}
	for epoch := int64(101); epoch <= 105; epoch++ {
		run(epoch)
	}
	early := size()
	for epoch := int64(106); epoch <= 160; epoch++ {
		run(epoch)
	}
	if late := size(); late > early {
		t.Fatalf("the record grew from %d to %d bytes: %s", early, late, record(t, c).Spec.Subject.Raw)
	}
}

// Without the API server nothing is answered but Unavailable, and nothing is ready.
func TestRecordsOutOfReach(t *testing.T) {
	down := errors.New("connection refused")
	c := fake.NewClientBuilder().WithScheme(kubetest.Scheme()).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return down
		},
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error { return down },
	}).Build()
	b := backend.New(backend.Options{Client: c, Namespace: "records"})
	if _, err := b.Fence(t.Context(), &volumeruntimev1alpha1.FenceRequest{VolumeId: vol, UpToEpoch: 1}); status.Code(err) != codes.Unavailable {
		t.Errorf("Fence: %v, want Unavailable", err)
	}
	resp, err := b.AssessHosts(t.Context(), &volumeruntimev1alpha1.AssessHostsRequest{Hosts: []*corev1alpha1.HostTarget{{Host: &corev1alpha1.HostIncarnation{Name: "host"}}}})
	if err != nil || len(resp.GetHosts()) != 1 || resp.GetHosts()[0].GetReady() || resp.GetHosts()[0].GetReadyReason() != "ProviderUnavailable" {
		t.Errorf("AssessHosts: %v, %v", resp, err)
	}
}

// flaky is a registry that does not answer at first.
type flaky struct{ fails int }

func (f *flaky) Resolve(ctx context.Context, reference, digest string) (v1alpha1.Image, error) {
	if f.fails--; f.fails >= 0 {
		return v1alpha1.Image{}, errors.New("connection reset")
	}
	return registry{}.Resolve(ctx, reference, digest)
}

// Whoever gave credentials has to see that they are not used.
func TestCredentialsAreNotUsed(t *testing.T) {
	b := backend.New(backend.Options{Client: inMemory(t), Namespace: "records", Images: registry{}})
	for _, given := range []bool{true, false} {
		id, src := fmt.Sprintf("vol-%v", given), source("missing:1")
		if given {
			src.GetOci().RegistryAuth = &volumeruntimev1alpha1.RegistryAuth{Username: "somebody", Password: "hunter2"}
		}
		var info *volumeruntimev1alpha1.VolumeInfo
		for range 2 {
			resp, err := b.CreateVolume(t.Context(), &volumeruntimev1alpha1.CreateVolumeRequest{VolumeId: id, SizeBytes: 1 << 20, Source: src})
			if err != nil {
				t.Fatal(err)
			}
			info = resp.GetVolume()
		}
		if info.GetState() != volumeruntimev1alpha1.VolumeState_VOLUME_STATE_FAILED || strings.Contains(info.GetMessage(), "credentials") != given || strings.Contains(info.GetMessage(), "hunter2") || strings.Contains(info.GetMessage(), "10.0.0.7") {
			t.Errorf("credentials given: %v; got %v", given, info)
		}
	}
}

func TestRegistryThatDoesNotAnswerIsAskedAgain(t *testing.T) {
	b := backend.New(backend.Options{Client: inMemory(t), Namespace: "records", Images: &flaky{fails: 2}})
	var states []string
	for range 5 {
		resp, err := b.CreateVolume(t.Context(), &volumeruntimev1alpha1.CreateVolumeRequest{VolumeId: vol, SizeBytes: 1 << 20, Source: source("worker:1")})
		if err != nil {
			t.Fatal(err)
		}
		states = append(states, resp.GetVolume().GetState().String()[len("VOLUME_STATE_"):])
	}
	if got := fmt.Sprint(states); got != "[PROVISIONING PROVISIONING PROVISIONING READY READY]" {
		t.Fatal(got)
	}
}
