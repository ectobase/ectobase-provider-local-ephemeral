---
title: "Operate"
description: "Room on the hosts, updates, lost hosts, and how to take a host or the provider away"
---

# Operate

The provider needs little care: plan the room on the hosts, and apply the CRD by hand with an update. If something
waits, see [When something is wrong](troubleshoot.md).

## Room on a host { #room-on-a-host }

`volumeplugin.flags.capacity` is how much the disks and the cached images may take together. If it is empty, that is 95%
of the file system. Each counts with its full size, even while the guest has written little, so that no guest ever finds
the file system full.

A disk that does not fit is refused, and the VM goes to another host. Before that, the plugin deletes the images that no
VM needed for the longest time.

While a host pulls an image, it needs more than the disk of the VM:

| Image | Room for the pull, besides the disk of the VM |
|---|---|
| raw, compressed or not | the size of the disk in the image |
| qcow2, not compressed | that, and the size of the qcow2 |
| qcow2, compressed (gzip, zstd) | about twice the size of the disk in the image, and 64 MiB |

The size of a compressed qcow2 is not known before it is unpacked, so the plugin reserves the most that it can be. After
the pull, the image takes only the size of its disk. **A small host may therefore refuse a VM whose disk alone would
fit.** If that happens, publish the image raw, or as a qcow2 whose layer is not compressed.

A pull has no time limit. It ends when it receives nothing for two minutes or stays below 1 MiB/s, and is then tried
again.

## Update { #update }

1. Apply the CRD, which Helm installs once and never updates. Do that in the API server that has
   [the records](../install.md#records), by default central's:

    ```sh
    kubectl --context central apply -f deploy/helm/ectobase-provider-local-ephemeral/crds/
    ```

2. Run `helm upgrade` for both releases, with their values. The running VMs go on.

## The records { #records }

Each volume has an `EphemeralVolumeRecord` in the namespace `ectobase-providers`:

```sh
kubectl --context central -n ectobase-providers get ephemeralvolumerecords
```

!!! danger "Do not edit or delete a record"

    It is the proof of who may still use the volume.

## When a host is lost

There is nothing to do for this provider. A Fence ends the right of the lost run, and the VM starts elsewhere with a new
disk.

The provider blocks nothing for that. So its entry in the Fence's `status.enforcers` says `Lifted` once every provider has
done its part, whatever became of the host, and a [Fence that stays](https://ectobase.dev/operate/fences/#a-fence-that-stays)
never waits for this one. [Forcing its end](https://ectobase.dev/operate/fences/#forcing-the-end-of-a-fence) puts no data of
this provider at risk. The other providers of the VM may have more to say.

## Take a host away

1. [Drain and remove the host](https://ectobase.dev/operate/remove-host/). Its VMs get new disks elsewhere.
2. Remove the label from its node, so that the plugin ends there.
3. Delete what is in `/var/lib/ectobase/local-ephemeral`.

## Remove the provider

Follow [Removing a provider](https://ectobase.dev/operate/change-providers/#removing-a-provider): delete the Machines and
Volumes of the class **before** you uninstall the chart, as only the volumeprovider can delete the volumes. The
VolumePool and the CRD stay after an uninstall. Delete them last.
