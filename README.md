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
- **The first VM of an image waits on each host** until the host has pulled the image. Later disks are
  clones of it, made at once. Images that no VM needed for the longest time are deleted when there is no room.
- **An image that turns out to be damaged** only when a host pulls it, as its content does not match its
  digest, say, is pulled again after 10 seconds, and then after waits that double up to 10 minutes. The VM waits, and
  its message says what is wrong.

## Images

An image is an [ectobase disk artifact](https://github.com/ectobase/ectobase/blob/main/docs/oci-disk-artifact.md),
raw or qcow2. The volume is pinned to the digest that was found when it was made, so a tag that moves later
does not change its disks.

Whoever creates a volume names the image, and so decides where the provider and the hosts connect to.
Restrict it with `--allowed-registry` on both the volumeprovider and the volumeplugin, or filter the egress.
The volume's message never shows what the other end answered; the log does. A qcow2 that names another file
is refused, and `qemu-img` runs under limits. While a qcow2 is converted, the host needs room for it as well
as for the disk in it.

A pull has no time limit, but it ends when it receives nothing for two minutes or stays below 1 MiB/s, and is
then tried again.

## What it is

This is an [ectobase](https://github.com/ectobase/ectobase) volume provider: a volumeprovider for the
pool, and a volumeplugin on every host, which makes the disks on the host's own file system. It is under
construction: the chart is not here yet.

## Development

`nix develop` has the tools. `make build`, `make lint`, `make test-short` (no API server) and `make test`
(with one, which it downloads). Run `make generate` after a change in `api/`.
