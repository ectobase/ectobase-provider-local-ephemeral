# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# The volumeplugin's tests that need XFS or btrfs, as root in a NixOS VM that has both
# (make test-vm). The test binaries are built in the dev shell; the VM sees the host's
# /nix/store, so the shell's tools run in it, by PATH.
{ pkgs }:
pkgs.testers.runNixOSTest {
  name = "local-ephemeral-host";
  nodes.host = {
    virtualisation = {
      cores = 2;
      memorySize = 2048;
      emptyDiskImages = [ 2048 2048 ];
    };
    documentation.enable = false;
    boot.supportedFilesystems = [ "xfs" "btrfs" ];
  };
  testScript = ''
    import os

    bindir, path = os.environ["ECTOBASE_VMTEST_BIN"], os.environ["ECTOBASE_VMTEST_PATH"]
    host.wait_for_unit("multi-user.target")
    tests = sorted(t for t in os.listdir(bindir) if t.endswith(".test"))
    assert tests, f"no tests in {bindir}"
    for t in tests:
        host.copy_from_host(f"{bindir}/{t}", f"/root/{t}")
    failed = []
    for fs, disk in (("xfs", "/dev/vdb"), ("btrfs", "/dev/vdc")):
        host.succeed(f"mkfs.{fs} {disk} && mkdir -p /mnt/{fs} && mount {disk} /mnt/{fs}")
        for t in tests:
            status, out = host.execute(f"cd /tmp && LOCAL_EPHEMERAL_TEST_DIR=/mnt/{fs} PATH={path}:$PATH /root/{t} -test.v -test.count=1 -test.timeout=10m -test.run '^(TestClone|TestHost)$' 2>&1")
            host.log(f"=== {t} on {fs} (exit {status}) ===\n{out}")
            # A test that was skipped shows nothing.
            if status != 0 or "--- PASS: Test" not in out or "--- SKIP" in out:
                failed.append(f"{t} on {fs}")
    assert not failed, f"failed: {failed}"
  '';
}
