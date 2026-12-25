// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Command ectobase-local-ephemeral-volumeprovider is the volumeprovider of one VolumePool
// of local ephemeral disks: core's volumeprovider, with the VolumeRuntime of pkg/backend
// in the same process. The disks are made by the volumeplugin of each host.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"google.golang.org/grpc"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	"github.com/ectobase/ectobase/eri/socket"
	"github.com/ectobase/ectobase/pkg/providercell"
	"github.com/ectobase/ectobase/pkg/volumeprovider"

	"github.com/ectobase/ectobase-provider-local-ephemeral/internal/probe"
	"github.com/ectobase/ectobase-provider-local-ephemeral/pkg/backend"
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	switch {
	case len(args) > 0 && args[0] == "probe":
		return probe.Run(args[1:], defaultRuntimeEndpoint, os.Stderr)
	case len(args) > 0 && args[0] == "register":
		return runRegister(args[1:], os.Stdout, os.Stderr)
	}
	c, err := parseFlags(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(os.Stderr, `usage: ectobase-local-ephemeral-volumeprovider --pool=POOL --capacity=SIZE --cell-certificate-dir=DIR --known-cells=DIR --known-cells-configmap=NS/NAME [flags]
       ectobase-local-ephemeral-volumeprovider probe [--endpoint=unix:///...] [--live] [--timeout=5s]
       ectobase-local-ephemeral-volumeprovider register --pool=POOL --service-account=NAME [--kubeconfig=PATH]
flags:
`)
		fs, _ := newFlagSet()
		fs.SetOutput(os.Stderr)
		fs.PrintDefaults()
		return 0
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&c.zap)))
	if err := start(ctrl.SetupSignalHandler(), c); err != nil {
		ctrl.Log.WithName("setup").Error(err, "running the volumeprovider")
		return 1
	}
	return 0
}

// start runs the volumeprovider until ctx ends.
func start(ctx context.Context, c *config) error {
	opts := c.options
	var err error
	if opts.Config, err = restConfig(c.kubeconfig); err != nil {
		return fmt.Errorf("loading central's kubeconfig: %w", err)
	}
	state := opts.Config
	if c.stateKubeconfig != "" {
		if state, err = restConfig(c.stateKubeconfig); err != nil {
			return fmt.Errorf("loading --state-kubeconfig: %w", err)
		}
	}
	records, err := backend.NewClient(state)
	if err != nil {
		return fmt.Errorf("reaching the API server with the records: %w", err)
	}
	conn, stop, err := serve(backend.New(backend.Options{Client: records, Namespace: c.stateNamespace, Images: &c.registries}), c.runtimeEndpoint)
	if err != nil {
		return fmt.Errorf("serving the VolumeRuntime: %w", err)
	}
	defer stop()
	opts.VolumeRuntime, opts.Cells = conn, providercell.New(c.cells)
	p, err := volumeprovider.New(opts)
	if err != nil {
		return err
	}
	return p.Start(ctx)
}

// serve serves b on the unix socket endpoint, in a directory of its own that only this
// user may enter, and returns a connection to it and what ends both.
func serve(b *backend.Backend, endpoint string) (*grpc.ClientConn, func(), error) {
	if err := os.MkdirAll(filepath.Dir(strings.TrimPrefix(endpoint, "unix://")), 0o700); err != nil {
		return nil, nil, err
	}
	lis, err := socket.Listen(endpoint)
	if err != nil {
		return nil, nil, err
	}
	srv := grpc.NewServer()
	b.Register(srv)
	go func() { _ = srv.Serve(lis) }()
	conn, err := socket.Dial(endpoint)
	if err != nil {
		srv.Stop()
		return nil, nil, err
	}
	return conn, func() { _ = conn.Close(); srv.GracefulStop() }, nil
}

// restConfig loads kubeconfig, or controller-runtime's default chain when it is empty.
func restConfig(kubeconfig string) (*rest.Config, error) {
	if kubeconfig != "" {
		return clientcmd.BuildConfigFromFlags("", kubeconfig)
	}
	return ctrl.GetConfig()
}
