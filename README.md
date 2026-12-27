<p align="center"><img src="docs/assets/logo.svg" alt="ectobase" width="240"></p>

# ectobase-provider-local-ephemeral

Disks for the VMs of [ectobase](https://github.com/ectobase/ectobase) on the hosts themselves, cloned from an
image on XFS or btrfs.

**These disks are not persistent.** A VM gets a new disk, made from its image, whenever it starts as a new run:
after a crash or a forced stop, after a move to another host, and when its host is drained, restarted or lost. What
was on the old disk is gone, and nobody can bring it back. For anything that has to stay use a persistent volume, for
example of [ectobase-provider-ceph](https://github.com/ectobase/ectobase-provider-ceph).

**Documentation: [local-ephemeral.ectobase.dev](https://local-ephemeral.ectobase.dev)**

| You want to | Read |
|---|---|
| know whether it fits | [When to use it](https://local-ephemeral.ectobase.dev/#when-to-use-it) |
| install it | [Install](https://local-ephemeral.ectobase.dev/install/) |
| make a VM with such a disk | [Use](https://local-ephemeral.ectobase.dev/use/) |
| find out why something waits | [When something is wrong](https://local-ephemeral.ectobase.dev/operate/troubleshoot/) |
| change it | [Contribute](https://local-ephemeral.ectobase.dev/contribute/) |

ectobase and this provider are prototypes. Nobody runs them in production yet.

## Build it

[Nix](https://nixos.org/download/) brings every tool:

```sh
nix develop
make build lint test
nix run .#docs-serve   # the documentation, while you edit it
```

## License

[Apache-2.0](LICENSE)
