// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Package version names the provider and its build.
package version

const (
	// Provider is the name both ERI endpoints report through Identity. A host tells its
	// plugins apart by it.
	Provider = "local-ephemeral.ectobase.dev"
	// Driver is the driver of the provider's connections.
	Driver = "local-ephemeral"
)

// Version is the build's version, set at link time with
// -ldflags "-X github.com/ectobase/ectobase-provider-local-ephemeral/internal/version.Version=<v>".
var Version = "dev"
