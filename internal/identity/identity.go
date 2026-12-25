// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Package identity is the ERI Identity service that both endpoints serve.
package identity

import (
	"context"
	"crypto/rand"
	"maps"
	"time"

	identityv1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/identity/v1alpha1"

	"github.com/ectobase/ectobase-provider-local-ephemeral/internal/version"
)

// readyTimeout is how long Probe waits for Ready. It is below a probe's own timeout, so
// that a slow API server makes the endpoint not ready, and does not break the probe.
const readyTimeout = 2 * time.Second

// Server is an Identity server. Each one is another instance to its callers, who then ask
// GetInfo again.
type Server struct {
	identityv1alpha1.UnimplementedIdentityServer

	service      string
	capabilities map[string]string
	ready        func(context.Context) error
	instance     string
}

// New returns the Identity of an endpoint that serves service. Probe answers ready while
// ready returns nil.
func New(service string, capabilities map[string]string, ready func(context.Context) error) *Server {
	return &Server{service: service, capabilities: capabilities, ready: ready, instance: rand.Text()}
}

func (s *Server) GetInfo(context.Context, *identityv1alpha1.GetInfoRequest) (*identityv1alpha1.GetInfoResponse, error) {
	return &identityv1alpha1.GetInfoResponse{
		Provider: version.Provider, Version: version.Version, Services: []string{s.service},
		Capabilities: maps.Clone(s.capabilities), ContractVersion: "v1alpha1", InstanceId: s.instance,
	}, nil
}

func (s *Server) Probe(ctx context.Context, _ *identityv1alpha1.ProbeRequest) (*identityv1alpha1.ProbeResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, readyTimeout)
	defer cancel()
	return &identityv1alpha1.ProbeResponse{Ready: s.ready(ctx) == nil, InstanceId: s.instance}, nil
}
