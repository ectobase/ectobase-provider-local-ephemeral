# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
{
  description = "ectobase-provider-local-ephemeral development environment";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    flake-utils.url = "github:numtide/flake-utils";
    # Core, for the theme and the build of the documentation. make bump-core moves it with go.mod.
    ectobase = {
      url = "github:ectobase/ectobase/2ef29413ecfbbe4d1338d5e2ce3fb913facd450f";
      inputs.nixpkgs.follows = "nixpkgs";
      inputs.flake-utils.follows = "flake-utils";
    };
  };

  outputs = { self, nixpkgs, flake-utils, ectobase, ... }:
    flake-utils.lib.eachSystem [ "x86_64-linux" ] (system:
      let
        pkgs = import nixpkgs { inherit system; };
        inherit (pkgs) lib;
        k8sSchemas = pkgs.callPackage ./nix/k8s-schemas.nix { };
      in
      {
        # hack/test-chart.sh, offline (make test-chart runs it in the dev shell).
        checks.chart = pkgs.callPackage ./nix/chart-check.nix {
          inherit k8sSchemas;
          src = lib.cleanSource ./.;
          chart = "deploy/helm/ectobase-provider-local-ephemeral";
          namespace = "ectobase-system";
          golden = "e2e";
        };
        # The volumeplugin's tests on real file systems (make test-vm runs the driver).
        checks.vm-host = import ./nix/vmtest { inherit pkgs; };

        checks.docs = self.packages.${system}.docs;

        # The binaries and their images, tagged with the revision; a dirty tree's ends in
        # -dirty.
        packages = import ./nix/packages.nix {
          inherit pkgs;
          rev = self.shortRev or self.dirtyShortRev or "unknown";
        } // {
          # The documentation site, with core's theme.
          docs = ectobase.lib.docs.mkSite {
            inherit pkgs;
            name = "ectobase-provider-local-ephemeral-docs";
            src = lib.fileset.toSource {
              root = ./.;
              # docs/reference shows the chart's values.
              fileset = lib.fileset.unions [ ./zensical.toml ./docs ./deploy/helm/ectobase-provider-local-ephemeral/values.yaml ];
            };
          };
        };

        # Serves the site while you edit it.
        apps.docs-serve = {
          type = "app";
          program = lib.getExe (ectobase.lib.docs.serve { inherit pkgs; });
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
            # ectoctl of the core above, built when it is first called.
            (writeShellScriptBin "ectoctl" ''exec nix run "path:${ectobase}#ectoctl" -- "$@"'')
          ];
          # hack/test-chart.sh validates against these.
          ECTOBASE_K8S_SCHEMAS = k8sSchemas;
        };
      });
}
