// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/ectobase/ectobase-provider-local-ephemeral/internal/charttest"
)

func TestChartFlags(t *testing.T) {
	fs, _ := newFlagSet()
	charttest.Flags(t, "volumeplugin", charttest.Args(t, "volumeplugin", "volumeplugin.enabled=true"), fs, parseFlags, "run-dir")
}
