// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/ectobase/ectobase-provider-local-ephemeral/internal/charttest"
)

func TestChartFlags(t *testing.T) {
	args := charttest.Args(t, "volumeprovider", "volumeprovider.enabled=true", "volumeprovider.flags.pool=p", "volumeprovider.flags.capacity=1Ti")
	fs, _ := newFlagSet()
	charttest.Flags(t, "volumeprovider", args, fs, parseFlags,
		"pool", "capacity", "known-cells", "known-cells-configmap", "cell-certificate-dir", "state-kubeconfig")
}
