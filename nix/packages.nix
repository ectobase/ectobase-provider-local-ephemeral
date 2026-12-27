# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# The binaries and their images (dockerTools). rev tags the images.
{ pkgs, rev }:
let
  lib = pkgs.lib;
  binary = name: pkgs.buildGoModule {
    pname = name;
    version = rev;
    src = lib.cleanSource ../.;
    subPackages = [ "cmd/${name}" ];
    vendorHash = lib.fileContents ./vendor-hash;
    # One name at every revision: the modules are fetched again only when
    # go.mod or go.sum change.
    overrideModAttrs = _: { name = "ectobase-provider-local-ephemeral-go-modules"; };
    env.CGO_ENABLED = "0";
    ldflags = [ "-s" "-w" "-X github.com/ectobase/ectobase-provider-local-ephemeral/internal/version.Version=${rev}" ];
    # make test runs the tests.
    doCheck = false;
  };
  # On PATH: the binary (the chart's exec probes) and its tools.
  image = name: user: tools: pkgs.dockerTools.buildLayeredImage {
    name = "ghcr.io/ectobase/${name}";
    tag = rev;
    contents = [ pkgs.cacert ];
    config = {
      Entrypoint = [ "${binary name}/bin/${name}" ];
      User = user;
      # The registry shows them, and links the image to its repository.
      Labels = {
        "org.opencontainers.image.source" = "https://github.com/ectobase/ectobase-provider-local-ephemeral";
        "org.opencontainers.image.revision" = rev;
      };
      Env = [
        "PATH=${lib.makeBinPath ([ (binary name) ] ++ tools)}"
        "SSL_CERT_FILE=/etc/ssl/certs/ca-bundle.crt"
      ];
    };
  };
  volumeprovider = "ectobase-local-ephemeral-volumeprovider";
  volumeplugin = "ectobase-local-ephemeral-volumeplugin";
in
{
  ${volumeprovider} = binary volumeprovider;
  ${volumeplugin} = binary volumeplugin;
  "image-${volumeprovider}" = image volumeprovider "65532:65532" [ ];
  "image-${volumeplugin}" = image volumeplugin "0:0" [ pkgs.qemu-utils pkgs.util-linux.bin ];
}
