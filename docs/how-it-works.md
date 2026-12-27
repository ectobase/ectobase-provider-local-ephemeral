---
title: "How it works"
description: "How a disk is made and deleted, and why nothing has to be cut off when a host is lost"
---

# How it works

One rule explains the rest: **every run of a VM gets a disk of its own, and no run ever gets the disk of another.**
A new run begins when the VM [moves, crashes or is recovered](https://ectobase.dev/how-it-works/lifecycle/#what-each-later-change-does).

```mermaid
flowchart LR
  registry[("registry")]:::host
  subgraph central
    vp["volumeprovider"]:::central
    rec["records"]:::central
  end
  subgraph host
    p["volumeplugin"]:::cell
    img["cached image"]:::cell
    disk["disk of this run"]:::cell
    vm["VM"]:::host
  end
  registry -- "digest, size" --> vp
  vp --- rec
  registry -- "image" --> p
  p --> img
  img -- "clone" --> disk
  disk --- vm
  classDef central fill:#FFE4D0,stroke:#D95F0E,color:#042D31
  classDef cell fill:#CFF1EC,stroke:#0D8A88,color:#042D31
  classDef host fill:#DCE9F5,stroke:#3F6E9A,color:#042D31
```

## From the image to the disk

1. **You make a Volume.** The volumeprovider reads the image's manifest, and writes its digest and size into the
   Volume's record. It does not pull the image.
2. **A VM starts on a host.** The volumeprovider writes into the record which run may use the Volume, and on which host.
3. **The host's computelet asks the volumeplugin for the disk.** If the host does not have the image yet, the plugin
   pulls it, turns it into a raw file and keeps it.
4. **The plugin clones the image.** On XFS and btrfs a clone shares its blocks with the original until one of them is
   written, so it takes no time and copies nothing. The file then gets the size of the Volume.
5. **The run ends.** The computelet lets go of the disk, and the plugin deletes the file once no process has it open.

While the VM is only powered off, its run goes on, so the disk stays.

## When the host is lost

ectobase starts a VM elsewhere only when the old run can no longer harm the new one. A provider with shared storage has
to [cut the lost host off](https://ectobase.dev/how-it-works/failure/) for that.

Here one write is enough: the volumeprovider records that the old run is over. The old run may still write to its disk on
the lost host. That harms nobody, because no other run ever gets that disk. The VM starts elsewhere with a new disk, and
there is nothing to lift when the host comes back.

The old disk is deleted on its host: when the computelet lets go of the old run, or when the plugin starts after a
restart of the host. Until then it takes its room there.

## What is on a host { #files }

Everything is below `/var/lib/ectobase/local-ephemeral`:

| Path | What it is | Kept |
|---|---|---|
| `disks/` | the disks, one file for each | until the run ends or the host restarts |
| `images/` | the images as raw files, named by their digest | until their room is needed |
| `records.json` | which run has which disk | until the host restarts |

- **After a restart of the host** no VM from before goes on, so the plugin deletes every disk before it serves.
- **After a restart or an update of the plugin** it reads `records.json` and goes on. The VMs notice nothing.
- **If `records.json` is missing although the host did not restart**, the plugin cannot tell whose the disks are. It does
  nothing at all until the host restarts.

## Who may do what

- **The volumeplugin** runs as root, without other privileges. It has no identity in Kubernetes or ectobase, and serves
  the computelet at a socket below `/run/ectobase`.
- **The volumeprovider** has its own identity in central, like [every provider](https://ectobase.dev/operate/providers/#provider-identities),
  and may read no Secret.
- **The image is not trusted.** `qemu-img` runs under limits. What a registry answered is only in the logs, never in the
  message that a user sees.
