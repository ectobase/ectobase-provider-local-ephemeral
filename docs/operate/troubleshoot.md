---
title: "When something is wrong"
description: "What a message of the provider means, and what to do"
---

# When something is wrong

Look at the Volume first, then at the Machine, then at the log of the plugin on the host:

```sh
kubectl --context central get volume worker-root -o yaml
kubectl --context central get machine worker -o yaml
kubectl --context cell-a -n ectobase-system logs daemonset/local-ephemeral-volumeplugin
```

For what has nothing to do with this provider, see [Machines that wait](https://ectobase.dev/operate/machines/) and
[Volumes that wait](https://ectobase.dev/operate/volumes/).

## The Volume is not ready

| `Ready=False` with | What it means | What to do |
|---|---|---|
| `Importing` | the provider looks for the image, or the registry does not answer. After 30 minutes it gives up | wait, and check the registry |
| `SourcePullFailed`, "the provider may not read it" | the Volume names a pull Secret. This provider takes public images only | take the Secret out, if the image is public |
| `SourcePullFailed`, and the phase is `Failed` | the image was not found, or nobody may pull it without credentials | correct the image or the registry, and make a new Volume |
| `SourceTooLarge` | the disk in the image is larger than the Volume | make a new, larger Volume |
| `SourceRejected` | the image is no [ectobase disk artifact](https://ectobase.dev/providers/disk-artifact/), or is damaged | publish it again, and make a new Volume |

A Volume that is `Failed` stays so. The log of the volumeprovider has the details that the message leaves out.

## The VM waits

| What you see | What it means | What to do |
|---|---|---|
| "the host is pulling the image …" | the host does not have the image yet | wait |
| "pulling the image … failed, and is tried again from …" | the message has the reason. The waits double from 10 seconds up to 10 minutes | correct the cause. A restart of the plugin tries at once |
| "no room for the local ephemeral disk …" | the disks and the images in use fill this host. The VM goes to another one, if there is one | make room, see [Room on a host](index.md#room-on-a-host) |
| "the disk of attachment … stays: a process has it open" | the process of the old VM still runs on the host | wait. The disk is deleted once the process has ended |
| the guest runs, and cannot write to its disk | the hypervisor may not write there | set [`vm-writable-paths`](../install.md#hosts), and `disk-group` if the VMs do not run as root |

## The volumeplugin does not run

| What you see | What it means | What to do |
|---|---|---|
| the pod stays at `ContainerCreating`, and its events name `/var/lib/ectobase/local-ephemeral` | the directory is missing on the host | [prepare the host](../install.md#hosts) |
| "cannot clone files, which needs XFS or btrfs" | the file system is of another kind, or is not mounted | mount the right one |
| "has files … but … records.json is missing" | the files in `disks/` or `images/` may be somebody else's, and the plugin would delete them | find out whose they are, and move them away |
| "another plugin uses the directory: waiting for its end" | the plugin of before still ends | wait. If it stays, two plugins have the same directory |
| the pod is not ready: "the records of this boot are missing" | `records.json` was deleted or damaged while the host ran. The plugin cannot tell which disks are in use, and does nothing | drain and restart the host |

## The volumeprovider does not run

| What you see | What it means | What to do |
|---|---|---|
| the pod ends again and again after the installation | it is not registered on its VolumePool yet. The job `<release>-register` does that | wait. If `helm` ran with `--wait`, install it again without |
| the pod is not ready | it cannot read [the records](../install.md#records) | check their API server, and that the CRD and the Role are there |
| a cell does not list the pool in `servingProviders` | the provider does not reach the cell | [check both sides](https://ectobase.dev/operate/providers/#check-both-sides) |
