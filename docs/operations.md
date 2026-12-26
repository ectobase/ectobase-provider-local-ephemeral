# Operating ectobase-provider-local-ephemeral

**The disks are not persistent.** What is on a disk is gone when the VM starts as a new run: after a crash or a
forced stop, a move, or a drain, restart or loss of its host. Nothing here can bring it back. See the
[README](../README.md).

## The two halves

| | where | what it does |
|---|---|---|
| volumeprovider | in central, one per VolumePool | says who may use a volume, and finds its image |
| volumeplugin | on every host | pulls images, makes and deletes the disks |

Both come with the Helm chart
[deploy/helm/ectobase-provider-local-ephemeral](../deploy/helm/ectobase-provider-local-ephemeral), whose
`values.yaml` explains each value. Its CRD (`crds/`) is installed by Helm once and never updated by it: apply it
by hand after an upgrade.

## Prepare each host

1. Make a file system of its own for the disks, **XFS or btrfs**, and mount it at
   `/var/lib/ectobase/local-ephemeral` at every boot, before the kubelet starts. The plugin clones each disk from
   its image, which other file systems cannot do; on them it ends with an error. If something else fills the file
   system, guests get write errors.
2. Let the hypervisor write there. For the Cloud Hypervisor provider set
   `--vm-writable-paths=/var/lib/ectobase/local-ephemeral/disks` (its value `vm-writable-paths`). Without it a
   guest cannot write its disk. If the VMs' processes do not run as root, give their group to the plugin with
   `volumeplugin.flags.disk-group`.

In the cell, install the chart with:

```yaml
volumeplugin:
  enabled: true
  nodeSelector: {ectobase.dev/local-ephemeral: "true"}   # the prepared hosts
```

The plugin runs as root, without other privileges and without an identity in Kubernetes or ectobase. It has the
host's `/run/ectobase` for its socket and for the mark that it began in this boot.

## Install the volumeprovider in central

```yaml
certManager:
  enabled: true
volumeprovider:
  enabled: true
  flags:
    pool: local-ephemeral
    capacity: 100Ti
```

`capacity` limits the sum of the volumes that the pool takes. It says nothing about the room on the hosts: central
does not know that, and each host refuses a disk that does not fit. If only some cells have prepared hosts, name
those cells with `reachable-from`.

Then make the class that users name:

```yaml
apiVersion: storage.ectobase.dev/v1alpha1
kind: VolumeClass
metadata:
  name: local-ephemeral
spec:
  provisioner: local-ephemeral.ectobase.dev
```

`allowExpansion: true` lets users change the size of the disks that later runs get. Keep "ephemeral" in the name of
the class: it is what tells users that their data does not stay. Live migration is not supported.

### Where the records are

The volumeprovider keeps one `EphemeralVolumeRecord` per volume in the namespace `ectobase-providers`, by default
in the kube-apiserver of central's cluster. While that API server is away, running VMs go on, but no VM with a
local ephemeral disk starts, in any cell. So a cell cannot start such a VM again on another host during that time.

To be independent of it, set `volumeprovider.state.kubeconfigSecret` to a Secret with the kubeconfig of another
API server. What that needs is in the ConfigMap `<release>-state`; the chart's notes have the command. Decide this
at the first installation: **the records are not moved, and must not change place while there are volumes.** Do not
edit or delete a record by hand. It has the proof of who may still use the volume.

## Room on a host

`volumeplugin.flags.capacity`, or 95% of the file system, is what the disks and the cached images may take
together. Each counts with its full size, even while the guest has written little, so that no guest ever finds
the file system full. A disk that does not fit is refused, and the VM goes to another host. Before that, the
images that were not needed for the longest time are deleted.

While a host pulls an image, it needs more than the disk of the VM:

| image | room for the pull, besides the disk of the VM |
|---|---|
| raw, compressed or not | the size of the disk in the image |
| qcow2, not compressed | that, and the size of the qcow2 |
| qcow2, compressed (gzip, zstd) | about twice the size of the disk in the image, and 64 MiB |

The size of a compressed qcow2 is not known before it is unpacked, so the most it can be is reserved. After the
pull the image keeps only the first line's room. **A small host may therefore refuse a VM whose disk alone would
fit.** Publish the image raw, or as a qcow2 whose layer is not compressed, if that happens.

## When something is wrong

| what you see | what it means |
|---|---|
| the plugin ends with "cannot clone files, which needs XFS or btrfs" | the file system of `--dir` is of another kind, or is not mounted |
| the plugin does not start, and says that the directory has files that are not its own | `--dir` has files in `disks/` or `images/`, but no records: check whose they are, and move them away |
| the plugin is not ready: "the records of this boot are missing" | `records.json` was deleted or damaged while the host ran. The plugin cannot tell which disks are in use, and does nothing any more. Drain and restart the host |
| a VM waits: "pulling the image … failed, and is tried again from …" | the message has the reason, the plugin's log the details. The waits double from 10 seconds up to 10 minutes; a restart of the plugin tries at once |
| a volume is `Failed` with a reason that begins with `SOURCE_` | its image is no ectobase disk artifact, or is damaged, or is larger than the volume. Make a new volume |
| a volume has `SourcePullFailed`, "pull secret …: the provider may not read it" | this provider takes public images only, and may read no Secret. Take the pull Secret out of the volume, if the image is public |
| "the disk of attachment … stays: a process has it open" | the VM's process still runs on the host. The disk is deleted once it has ended |

A restart or an update of the plugin touches no running VM. After a restart of the host the plugin deletes every
disk before it serves: no VM from before continues.

## When a host is lost

A Fence ends the right of the lost run to the volume, and the VM starts elsewhere with a new disk. Nothing is
blocked for that, as nobody else ever gets the old disk. So the provider's entry on the Fence (`status.enforcers`)
says `Lifted` once every provider has done its part, whatever became of the host, and the Fence object does not wait
for this one.
Forcing that end (`runtime.ectobase.dev/force-lift`) puts no data of this provider at risk. The other
providers of the VM may have more to say.

The old disk is deleted on its host, not by the Fence: when the host's computelet lets go of the old run, or when the
plugin starts after a restart of the host. Until then it takes its room there.

## Take a host or the provider away

Drain the host first. Its VMs get new disks elsewhere. When no VM is left, the directory can be deleted.

Delete the volumes before you uninstall the volumeprovider: it alone can delete them. The VolumePool and the CRD
stay after an uninstall.
