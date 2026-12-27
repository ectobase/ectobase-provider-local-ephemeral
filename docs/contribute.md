---
title: "Contribute"
description: "Build and test the provider, and where the rules for a change are"
---

# Contribute

The rules are those of ectobase: [Conventions](https://ectobase.dev/contribute/conventions/),
[Testing](https://ectobase.dev/contribute/testing/), [Continuous integration](https://ectobase.dev/contribute/ci/),
[Dependencies](https://ectobase.dev/contribute/dependencies/) and [Release](https://ectobase.dev/contribute/releasing/).
This page has what is different here.

## Build and test

[Nix](https://nixos.org/download/) brings every tool:

```sh
nix develop
make build lint
make test-short        # without an API server
make test              # with one, which it downloads
make test-vm           # the volumeplugin on XFS and btrfs, in a VM. Needs /dev/kvm, not root
```

`make ci` lists what CI runs, and `make ci GROUP=<name>` runs a group as CI does. There are no models and no
end-to-end tests here, so every group runs on each pull request that is ready for review.

| You changed | Run |
|---|---|
| `api/`, a flag or `go.mod` | `make generated` |
| the chart | `make chart-golden`, and read the diff |
| a page | `nix run .#docs-serve` to see it, and `nix build .#docs` to check the links |

## Where things are

| Path | What is in it |
|---|---|
| `pkg/backend` | the volumeprovider's side, who may use a volume: `VolumeRuntime` of ERI |
| `pkg/hostplugin` | the volumeplugin, with the disks, images and records of a host: `VolumePlugin` of ERI |
| `pkg/images` | finding and pulling images |
| `api/` | the `EphemeralVolumeRecord` |
| `cmd/` | the two programs |

Both sides pass ectobase's conformance suite, which `make test` runs.

## Follow core { #follow-core }

The workflow `bump-core` opens a pull request that moves [core](https://github.com/ectobase/ectobase), at once when core is
released, and each Monday to its newest commit. There is one such pull request, and a newer run updates it. By hand:

```sh
make bump-core generated REV=<a commit of core>
```

This changes `go.mod` and the flake's input together. `go.mod` names a commit of core, also for a release.
To build against a checkout of core beside this one, run
`make dev-workspace` ([Work across the repositories](https://ectobase.dev/contribute/repositories/)).

## Images of main { #images }

The workflow `images` publishes the images of the newest commit of `main`, with its short hash as the tag. The
[end-to-end tests](https://e2e.ectobase.dev) pull them. They are not releases, and are deleted after 30 days:
[Images of main](https://ectobase.dev/contribute/ci/#images).
