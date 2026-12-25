# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
{
  description = "ectobase-provider-local-ephemeral development environment";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    flake-utils.url = "github:numtide/flake-utils";
  };

  outputs = { self, nixpkgs, flake-utils, ... }:
    flake-utils.lib.eachSystem [ "x86_64-linux" ] (system:
      let
        pkgs = import nixpkgs { inherit system; };
        k8sSchemas = pkgs.callPackage ./nix/k8s-schemas.nix { };
      in
      {
        # hack/test-chart.sh, offline (make test-chart runs it in the dev shell).
        checks.chart = pkgs.callPackage ./nix/chart-check.nix {
          inherit k8sSchemas;
          src = pkgs.lib.cleanSource ./.;
          chart = "deploy/helm/ectobase-provider-local-ephemeral";
          namespace = "ectobase-system";
          golden = "e2e";
        };
        # The volumeplugin's tests on real file systems (make test-vm runs the driver).
        checks.vm-host = import ./nix/vmtest { inherit pkgs; };

        # The binaries and their images, tagged with the revision; a dirty tree's ends in
        # -dirty.
        packages = import ./nix/packages.nix {
          inherit pkgs;
          rev = self.shortRev or self.dirtyShortRev or "unknown";
        };

        devShells.default = pkgs.mkShell {
          packages = with pkgs; [
            go
            golangci-lint
            gnumake
            git
            qemu-utils # qemu-img, for images that are qcow2
            util-linux # prlimit, which limits it
            distribution # the registry of the tests
            kubernetes-helm
            kubeconform
          ];
          # hack/test-chart.sh validates against these.
          ECTOBASE_K8S_SCHEMAS = k8sSchemas;
        };
      });
}
