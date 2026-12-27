---
title: "Install"
description: "Prepare the hosts, and install the two halves of the provider with its chart"
---

# Install

The provider has two halves, and one chart for both:

| Half | Where | What it does |
|---|---|---|
| volumeprovider | in central, one for each VolumePool | says who may use a volume, and finds its image |
| volumeplugin | in the cell, on each host | pulls the images, makes the disks and deletes them |

You need central and a cell. The commands call their contexts `central` and `cell-a`, as ectobase's guide does. Run
them in a checkout of this repository:

- With [images that you built](https://ectobase.dev/operate/install/#build-from-source), add
  `--set image.tag=<revision>` to each `helm` command.
- With a [release](https://github.com/ectobase/ectobase-provider-local-ephemeral/releases), use the chart
  `oci://ghcr.io/ectobase/charts/ectobase-provider-local-ephemeral --version <version>` in place of the directory.

## 1. Decide where the records are { #records }

The volumeprovider keeps one small object for each volume, an `EphemeralVolumeRecord`. It says who may still use the
volume. By default the records are in the kube-apiserver of central's cluster.

While that API server is away, running VMs go on, but **no VM with a local ephemeral disk starts, in any cell**. So a
cell cannot start such a VM again on another host during that time. To be independent of it, keep the records in
another API server:

1. Put a kubeconfig for that API server into a Secret of central's cluster, in the namespace `ectobase-providers`. It
   has the key `kubeconfig`, and a key for each file that the kubeconfig names.
2. Set `volumeprovider.state.kubeconfigSecret` to the name of the Secret.
3. After the installation, apply there what the volumeprovider needs: the CRD, a ServiceAccount and a Role. The notes
   that `helm install` prints have the command. The volumeprovider is ready once they are there.

!!! danger "Decide before the first volume"

    The records are not moved. Do not change this setting while there are volumes.

## 2. Prepare each host { #hosts }

1. **Make a file system** for the disks, XFS or btrfs, and mount it at `/var/lib/ectobase/local-ephemeral` at every
   boot, before the kubelet starts. The plugin clones each disk from its image, which other file systems cannot do.
   Keep everything else away from it: a guest gets write errors when its disk finds the file system full.

    !!! warning "If the host's root is XFS or btrfs too"

        The plugin cannot tell then that the mount is missing, and the disks fill the root. Let the kubelet wait for
        the mount, with `RequiresMountsFor=/var/lib/ectobase/local-ephemeral` in its systemd unit.

2. **Let the hypervisor write there.** With the Cloud Hypervisor provider, set this in the values of its chart:

    ```yaml
    machineruntime:
      flags:
        vm-writable-paths: /var/lib/ectobase/local-ephemeral/disks
    ```

    Without it a guest cannot write to its disk. That runtime waits on a host until the directory is there, and the
    volumeplugin makes it.

3. **Label the host's node**, so that the plugin runs there:

    ```sh
    kubectl --context cell-a label node worker-1 ectobase.dev/local-ephemeral=true
    ```

## 3. Install the volumeprovider in central { #central }

1. Write `local-ephemeral-central.yaml`:

    ```yaml
    certManager:
      enabled: true
    volumeprovider:
      enabled: true
      flags:
        pool: local-ephemeral      # the VolumePool, at most 37 characters
        capacity: 100Ti            # the most that all its volumes may take together
        # reachable-from: disks=local                # if only the cells with this label have prepared hosts
        # allowed-registry: [registry.example.com]   # see "Restrict the registries"
    ```

    `capacity` says nothing about the room on the hosts. Central does not know that, and each host refuses a disk
    that does not fit.

    `certManager.enabled` lets cert-manager issue the certificate for the cells. With a PKI of your own, leave it out
    and fill the Secret that [the chart's values](reference/chart.md) describe.

2. Install it in another namespace than `ectobase-providers`. Leave out `--wait`: it holds back the job that registers
   the provider.

    ```sh
    helm --kube-context central install local-ephemeral deploy/helm/ectobase-provider-local-ephemeral \
      -n ectobase-system -f local-ephemeral-central.yaml
    ```

3. See that the pool is ready:

    ```sh
    kubectl --context central wait volumepool/local-ephemeral --for=condition=Ready --timeout=5m
    ```

## 4. Install the volumeplugin in the cell { #cell }

1. Write `local-ephemeral-cell.yaml`:

    ```yaml
    volumeplugin:
      enabled: true
      nodeSelector: {ectobase.dev/local-ephemeral: "true"}
      tolerations:
        - {key: ectobase.dev/host, operator: Exists, effect: NoSchedule}
      # flags:
      #   disk-group: "64055"                        # the group of the VMs' processes, if they do not run as root
      #   allowed-registry: [registry.example.com]   # as in central
    ```

2. Install it in the namespace of the cell's release:

    ```sh
    helm --kube-context cell-a install local-ephemeral deploy/helm/ectobase-provider-local-ephemeral \
      -n ectobase-system -f local-ephemeral-cell.yaml
    ```

3. See that the pod of every prepared host is ready:

    ```sh
    kubectl --context cell-a -n ectobase-system rollout status daemonset/local-ephemeral-volumeplugin
    ```

    ectobase's guide shows how [central and the hosts see the provider](https://ectobase.dev/operate/providers/#check-both-sides).

## 5. Make the class { #class }

```sh
kubectl --context central apply -f - <<EOF
apiVersion: storage.ectobase.dev/v1alpha1
kind: VolumeClass
metadata:
  name: local-ephemeral
spec:
  provisioner: local-ephemeral.ectobase.dev
  allowExpansion: true
EOF
```

Keep "ephemeral" in its name. It is what tells users that their data does not stay. `allowExpansion` lets them change
the size of the disks that later runs get.

Now [make a VM with such a disk](use.md).

## Restrict the registries { #registries }

Whoever makes a volume names its image, and so decides where the provider and the hosts connect to. Set
`allowed-registry` for **both halves** to the hosts that may be reached: the registries, their token services and
their blob stores. Or filter the egress of both. Without either, every address can be reached.

A registry without TLS has to be in `plain-http-registry`, for both halves too.
