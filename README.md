# ectobase-provider-local-ephemeral

**The disks of this provider are not persistent.** A VM gets a new disk, made from its image, whenever
it starts as a new run: after a crash or a forced stop, after a move to another host, and when its host
is drained, restarted or lost. What was on the old disk is gone, and nobody can bring it back. The
content stays only while the VM remains on its host: through a reboot from inside the guest and through
a power cycle.

They are for VMs that keep nothing on their disk, or whose application copies its data by itself. For
anything else use a persistent volume, for example of
[ectobase-provider-ceph](https://github.com/ectobase/ectobase-provider-ceph).

## What to know

- **Growing a volume** changes the size of the disks that are made from then on. A disk that is there keeps
  its size, so the VM sees the new one with its next run.
- **Only public images.** The hosts pull the images without credentials. If a volume was created with
  credentials for a registry, they are not used, and the volume's message says so when the image cannot be
  pulled.
- **A host without room** for the whole disk refuses it, and the VM goes to another host.

## What it is

This is an [ectobase](https://github.com/ectobase/ectobase) volume provider: a volumeprovider for the
pool, and a volumeplugin on every host, which makes the disks on the host's own file system. It is under
construction: pulling images and the chart are not here yet.

## Development

`nix develop` has the tools. `make build`, `make lint`, `make test-short` (no API server) and `make test`
(with one, which it downloads). Run `make generate` after a change in `api/`.
