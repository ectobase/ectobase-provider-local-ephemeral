---
icon: lucide/hard-drive
title: "Home"
description: "Disks for ectobase's VMs on the hosts themselves. They are not persistent."
hide:
  - navigation
  - toc
---

<div class="ectobase-hero" markdown="1">
<div class="ectobase-hero__content" markdown="1">

# Local ephemeral disks

Disks for the VMs of [ectobase](https://ectobase.dev) on the hosts themselves. They are cloned from an image in
an instant, need no storage cluster, and are gone when the VM leaves its host.

[Install :material-arrow-right:](install.md){ .md-button .md-button--primary }
[Use](use.md){ .md-button }

</div>
<div class="ectobase-hero__logo" markdown="1">

![The logo of ectobase, an octopus in an astronaut's helmet](assets/logo.svg)

</div>
</div>

!!! danger "What is on these disks is not kept"

    A VM gets a new disk, made from its image, whenever it starts as a new run. What was on the old disk is
    gone, and nobody can bring it back.

| What happens to the VM | Its disk |
|---|---|
| a reboot from inside the guest | stays |
| it is powered off and on again | stays |
| it crashes, or its power off has to be forced | **new, your data is gone** |
| it moves to another host, or its host is drained | **new, your data is gone** |
| its host restarts or is lost | **new, your data is gone** |

## When to use it

| Your VM | Take |
|---|---|
| keeps nothing on its disk, such as a worker or a build machine | a local ephemeral disk |
| copies its data to other VMs by itself, and can lose one copy at any time | a local ephemeral disk |
| needs room for temporary files beside a persistent boot disk | a local ephemeral disk as the second one |
| has data that only it has | a persistent disk, such as one of the [Ceph provider](https://github.com/ectobase/ectobase-provider-ceph) |
| has to move live, without a restart | a persistent disk. A VM with a local ephemeral disk only [moves offline](https://ectobase.dev/how-it-works/migration/) |

## What you need

- An [ectobase](https://ectobase.dev/operate/install/) with a cell. The provider has a part in central and one on each host.
- On each host a file system of its own for the disks, XFS or btrfs.
- Images that anybody may pull. The hosts have no credentials for a registry.

!!! warning "A prototype"

    ectobase and this provider are prototypes. Nobody runs them in production yet, and a new version can need
    a new installation. [Status and limits](https://ectobase.dev/get-started/status/) says what works.
