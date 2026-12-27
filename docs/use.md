---
title: "Use"
description: "A VM with a local ephemeral disk: the image, the Volume and the Machine"
---

# Use

This page makes a VM whose disk is on its host. The operator has made the class `local-ephemeral`
([Install](install.md#class)).

!!! danger "Keep nothing on it that you need"

    The disk is new after a crash, a move and a restart of the host. [The start page](index.md) has the whole list.

## Make a VM

1. **Publish the image** as an [ectobase disk artifact](https://ectobase.dev/providers/disk-artifact/), raw or qcow2,
   where it can be pulled without credentials.

2. **Make the Volume and the Machine**, both in your namespace. The class `small` and the network are those of
   [The first Machine](https://ectobase.dev/operate/first-machine/#create-the-vm):

    ```yaml
    apiVersion: storage.ectobase.dev/v1alpha1
    kind: Volume
    metadata:
      name: worker-root
      namespace: default
    spec:
      volumeClassRef: {name: local-ephemeral}
      size: 10Gi                    # at least the size of the disk in the image
      source:
        image:
          reference: registry.example.com/disks/ubuntu:24.04
    ---
    apiVersion: compute.ectobase.dev/v1alpha1
    kind: Machine
    metadata:
      name: worker
      namespace: default
    spec:
      power: "On"
      machineClassRef: {name: small}
      interfaces:
        - name: net0
          attachment:
            className: evpn
            ref: {apiGroup: evpn.ectobase.dev, kind: Network, name: demo}
      volumes:                      # the VM boots from the first
        - name: root
          volumeRef: {name: worker-root}
    ```

3. **Wait until it runs:**

    ```sh
    kubectl wait volume/worker-root --for=condition=Ready --timeout=1m
    kubectl wait machine/worker --for=jsonpath='{.status.state}'=Running --timeout=10m
    ```

    The Volume is ready once its image was found. The first VM of an image then waits until its host has pulled it.
    Later disks on that host are clones of it, made at once.

## A blank disk

Leave out `source`, and each run gets a blank disk. That is room for temporary files beside a persistent boot disk:
name the Volume second in the Machine's `volumes`. The guest has to make a file system on it at every new run.

## What to know

- **The image is fixed when the Volume is made.** The Volume keeps the digest that the reference had then. If the tag
  moves later, its disks do not change. Make a new Volume for a new image.
- **Growing the Volume** changes the size of the disks that are made from then on. The disk that is there keeps its
  size, so the VM sees the new one with its next run. A Volume cannot shrink.
- **A pull Secret does not help.** A Volume with `pullSecretRef` stays at `SourcePullFailed`, because the provider may
  not read Secrets.
- **There is no encryption at rest and no live migration.**
- **A qcow2 that refers to another file is refused**, and so is an image whose content does not match its digest.

If the Volume or the VM waits, its message says for what. [When something is wrong](operate/troubleshoot.md) explains it.
