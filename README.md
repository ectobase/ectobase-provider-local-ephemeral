# ectobase-provider-local-ephemeral

**The disks of this provider are not persistent.** A VM gets a new disk, made from its image, whenever
it starts as a new run: after a crash or a forced stop, after a move to another host, and when its host
is drained, restarted or lost. What was on the old disk is gone, and nobody can bring it back. The
content stays only while the VM remains on its host: through a reboot from inside the guest and through
a power cycle.

They are for VMs that keep nothing on their disk, or whose application copies its data by itself. For
anything else use a persistent volume, for example of
[ectobase-provider-ceph](https://github.com/ectobase/ectobase-provider-ceph).

This is an [ectobase](https://github.com/ectobase/ectobase) volume provider: a volumeprovider for the
pool, and a volumeplugin on every host, which makes the disks on the host's own file system. It is under
construction: the volumeplugin and the chart are not here yet.

## Development

`nix develop` has the tools. `make build`, `make lint`, `make test-short` (no API server) and `make test`
(with one, which it downloads). Run `make generate` after a change in `api/`.
