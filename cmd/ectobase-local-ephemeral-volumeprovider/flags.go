// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	runtimev1alpha1 "github.com/ectobase/ectobase/api/runtime/v1alpha1"
	"github.com/ectobase/ectobase/pkg/providercell"
	"github.com/ectobase/ectobase/pkg/volumeprovider"

	"github.com/ectobase/ectobase-provider-local-ephemeral/internal/version"
	"github.com/ectobase/ectobase-provider-local-ephemeral/pkg/images"
)

const defaultRuntimeEndpoint = "unix:///run/ectobase-local-ephemeral/volume-runtime.sock"

// config is the parsed command line. Its options lack what main makes: central's config,
// the cells and the connection to the VolumeRuntime.
type config struct {
	kubeconfig      string
	stateKubeconfig string
	stateNamespace  string
	runtimeEndpoint string
	options         volumeprovider.Options
	cells           providercell.Config
	registries      images.Registries
	zap             zap.Options
}

// newFlagSet returns the binary's flags, and a function that checks them once parsed.
func newFlagSet() (*flag.FlagSet, func() (*config, error)) {
	fs := flag.NewFlagSet("ectobase-local-ephemeral-volumeprovider", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	c := &config{}
	o := &c.options
	var capacity, poolLabels, reachableFrom string
	var leaderElect bool

	// Core's flags, named as in core's cmd/ectobase-volumeprovider.
	fs.StringVar(&c.kubeconfig, "kubeconfig", "", "Kubeconfig of central; empty uses the in-cluster config or $KUBECONFIG.")
	fs.StringVar(&o.Pool, "pool", "", "VolumePool this volumeprovider serves (required).")
	fs.StringVar(&o.Provisioner, "provisioner", version.Provider, "Provisioner of the VolumeClasses the pool serves.")
	fs.StringVar(&capacity, "capacity", "", "Total size of the volumes the pool takes, e.g. 100Ti (required). It is no measure of the room on the hosts: each host refuses a disk that does not fit.")
	fs.StringVar(&poolLabels, "pool-labels", "", "Topology labels of the VolumePool, as k=v,k2=v2.")
	fs.StringVar(&reachableFrom, "reachable-from", "", "Label selector over ComputeCell labels: the cells whose hosts run the volume plugin; empty means every cell.")
	fs.DurationVar(&o.ResyncInterval, "resync-interval", volumeprovider.DefaultResyncInterval, "How often the endpoint is checked and the pool reported.")
	fs.DurationVar(&o.CallTimeout, "call-timeout", volumeprovider.DefaultCallTimeout, "How long one ERI call may take.")
	fs.BoolVar(&leaderElect, "leader-elect", true, "Elect a leader, in central and in each cell, so that one volumeprovider per pool is active.")
	fs.StringVar(&o.LeaderElectionNamespace, "leader-election-namespace", runtimev1alpha1.ProviderNamespace, "Namespace of the leader-election Lease in central.")
	fs.StringVar(&o.ProviderLeaseNamespace, "provider-lease-namespace", runtimev1alpha1.DefaultProviderLeaseNamespace, "Namespace of the provider Lease in central: the core controller manager's --provider-lease-namespace.")
	fs.StringVar(&o.MetricsBindAddress, "metrics-bind-address", "0", "Address the metrics endpoint binds to; 0 disables it.")
	c.cells.BindFlags(fs)

	fs.StringVar(&c.stateKubeconfig, "state-kubeconfig", "", "Kubeconfig of the API server that holds the EphemeralVolumeRecords; empty: the one of --kubeconfig. While it is away, running VMs go on, but no VM with a local ephemeral disk starts, in any cell. Never change it while there are volumes: the records are not moved.")
	fs.StringVar(&c.stateNamespace, "state-namespace", runtimev1alpha1.ProviderNamespace, "Namespace of the EphemeralVolumeRecords in that API server.")
	fs.StringVar(&c.runtimeEndpoint, "runtime-endpoint", defaultRuntimeEndpoint, "Unix socket of the VolumeRuntime in this process.")
	c.registries.BindFlags(fs)
	c.zap.BindFlags(fs)
	return fs, func() (*config, error) {
		if o.Pool == "" || capacity == "" || c.cells.CertificateDir == "" {
			return nil, errors.New("--pool, --capacity and --cell-certificate-dir are required: every VM is run by its cell")
		}
		if err := c.cells.Check(); err != nil {
			return nil, err
		}
		var err error
		if o.Capacity, err = resource.ParseQuantity(capacity); err != nil {
			return nil, fmt.Errorf("--capacity: %w", err)
		}
		o.DisableLeaderElection = !leaderElect
		if poolLabels != "" {
			if o.Labels, err = labels.ConvertSelectorToLabelsMap(poolLabels); err != nil {
				return nil, fmt.Errorf("--pool-labels: %w", err)
			}
		}
		if reachableFrom != "" {
			if o.ReachableFrom, err = metav1.ParseToLabelSelector(reachableFrom); err != nil {
				return nil, fmt.Errorf("--reachable-from: %w", err)
			}
		}
		return c, nil
	}
}

func parseFlags(args []string) (*config, error) {
	fs, finish := newFlagSet()
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	return finish()
}
