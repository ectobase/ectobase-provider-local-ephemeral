// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package backend_test

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/ectobase/ectobase/eri/conformance"
	"github.com/ectobase/ectobase/eri/eristatus"
	volumeruntimev1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/volumeruntime/v1alpha1"

	"github.com/ectobase/ectobase-provider-local-ephemeral/api/v1alpha1"
	"github.com/ectobase/ectobase-provider-local-ephemeral/internal/kubetest"
	"github.com/ectobase/ectobase-provider-local-ephemeral/pkg/backend"
)

func TestMain(m *testing.M) { os.Exit(kubetest.Main(m)) }

// imageSize is the size of the disk in every image of registry that has one.
const imageSize = 1 << 20

// registry answers for the images of the tests, by the last part of their names.
type registry struct{}

func (registry) Resolve(_ context.Context, reference, digest string) (v1alpha1.Image, error) {
	switch name := reference[strings.LastIndexByte(reference, '/')+1:]; {
	case strings.HasPrefix(name, "missing"):
		return v1alpha1.Image{}, &backend.SourceError{Message: "the registry has no such artifact"}
	case strings.HasPrefix(name, "invalid"):
		return v1alpha1.Image{}, &backend.SourceError{Reason: eristatus.ReasonSourceInvalid, Message: "the artifact has two layers"}
	case strings.HasPrefix(name, "large"):
		return v1alpha1.Image{Digest: "sha256:1a", VirtualSizeBytes: 1 << 40}, nil
	case digest == "":
		digest = "sha256:0d"
	}
	return v1alpha1.Image{Digest: digest, VirtualSizeBytes: imageSize}, nil
}

func source(name string) *volumeruntimev1alpha1.VolumeSource {
	return &volumeruntimev1alpha1.VolumeSource{Kind: &volumeruntimev1alpha1.VolumeSource_Oci{Oci: &volumeruntimev1alpha1.OCIImage{Reference: "registry.example/disks/" + name}}}
}

// inMemory is an API server in this process. It refuses a write at an old version, as a
// real one does. It sets the time of creation, which the fake leaves out.
func inMemory(t *testing.T) client.Client {
	t.Helper()
	return fake.NewClientBuilder().WithScheme(kubetest.Scheme()).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(ctx context.Context, w client.WithWatch, o client.Object, opts ...client.CreateOption) error {
			o.SetCreationTimestamp(metav1.Now())
			return w.Create(ctx, o, opts...)
		}}).Build()
}

// serve serves a backend with the records in c until the test ends.
func serve(t *testing.T, o backend.Options) *grpc.ClientConn {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	backend.New(o).Register(srv)
	go func() { _ = srv.Serve(lis) }()
	conn, err := grpc.NewClient("passthrough:///backend", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(); srv.Stop() })
	return conn
}

func TestConformance(t *testing.T) {
	conform(t, inMemory(t), "records")
}

// TestConformanceAPIServer also has the CRD and its schema in it.
func TestConformanceAPIServer(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is not set: make test sets it")
	}
	c, cfg := kubetest.Start(t)
	own, err := backend.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	conform(t, own, kubetest.Namespace(t, c))
}

func conform(t *testing.T, c client.Client, namespace string) {
	o := backend.Options{Client: c, Namespace: namespace, Images: registry{}}
	conn := serve(t, o)
	conformance.VolumeRuntime(t, conformance.VolumeRuntimeFixture{
		Dial:             func(*testing.T) grpc.ClientConnInterface { return conn },
		Restart:          func(*testing.T) { conn = serve(t, o) },
		Source:           source("worker:1"),
		OtherSource:      source("worker:2"),
		OversizedSource:  source("large:1"),
		UnpullableSource: source("missing:1"),
		InvalidSource:    source("invalid:1"),
		PollInterval:     10 * time.Millisecond,

		NoAddressFencing: true, ExcludesWithoutAddresses: true,
	})
	left := &v1alpha1.EphemeralVolumeRecordList{}
	if err := c.List(t.Context(), left, client.InNamespace(namespace)); err != nil || len(left.Items) > 0 {
		t.Errorf("records left after the suite: %d (%v)", len(left.Items), err)
	}
}

// TestConformanceWithoutImages is of a provider that only makes blank disks.
func TestConformanceWithoutImages(t *testing.T) {
	o := backend.Options{Client: inMemory(t), Namespace: "records"}
	conn := serve(t, o)
	conformance.VolumeRuntime(t, conformance.VolumeRuntimeFixture{
		Dial: func(*testing.T) grpc.ClientConnInterface { return conn }, Restart: func(*testing.T) { conn = serve(t, o) },
		NoAddressFencing: true, ExcludesWithoutAddresses: true,
	})
}
