# shellcheck shell=bash
# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# The groups of hack/ci.sh in this repository: NAME WHEN MINUTES DESCRIPTION. A draft pull request
# runs those with draft. A ready one and main run those with ready too. Once a week main runs all,
# those with weekly too. After the minutes the job is stopped.
# shellcheck disable=SC2034 # hack/ci.sh reads it
groups='
lint         draft  30  linters, workflows, scripts
generated    ready  30  generated files, go.mod, go.sum and the vendor hash are current
nix          ready  45  the chart, the documentation, all packages, each image starts
govulncheck  ready  20  known vulnerabilities that the Go code calls
unit         ready  40  every Go test, with an API server
vm           ready  40  the volumeplugin on XFS and btrfs, in a VM
'

run_vm() { make test-vm; }
