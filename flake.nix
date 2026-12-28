{
  description = "wdbps: a reader of PDF documents, drawn with ggui and ggpdf";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";

  outputs =
    { self, nixpkgs }:
    let
      inherit (nixpkgs) lib;

      forAllSystems =
        f:
        lib.genAttrs [
          "x86_64-linux"
          "aarch64-linux"
          "aarch64-darwin"
        ] (system: f nixpkgs.legacyPackages.${system});

      # What a ggui window opens at run time through purego, by name. Nix
      # has no global library path for those names to resolve in, so the
      # Linux ones are listed here, as ggui's flake lists them.
      runtimeLibraries =
        pkgs:
        lib.optionals pkgs.stdenv.hostPlatform.isLinux (
          with pkgs;
          [
            libGL
            vulkan-loader
            wayland
            libxkbcommon
            libx11
            libxcursor
            libxext
            libxi
            libxinerama
            libxrandr
            libxrender
          ]
        );

      wdbps =
        pkgs:
        # The Go that go.mod names.
        pkgs.buildGo127Module {
          pname = "wdbps";
          version = "0-unstable-${
            lib.concatStringsSep "-" [
              (lib.substring 0 4 self.lastModifiedDate)
              (lib.substring 4 2 self.lastModifiedDate)
              (lib.substring 6 2 self.lastModifiedDate)
            ]
          }";

          src = lib.fileset.toSource {
            root = ./.;
            fileset = lib.fileset.unions [
              ./go.mod
              ./go.sum
              (lib.fileset.fileFilter (file: file.hasExt "go") ./.)
            ];
          };

          vendorHash = "sha256-OqYzQFsMGyv5vnO2izHiPABon5VYjoZ75FSGmrWk39Y=";

          env.CGO_ENABLED = 0;

          ldflags = [
            "-s"
            "-w"
          ];

          nativeBuildInputs = lib.optionals pkgs.stdenv.hostPlatform.isLinux [ pkgs.makeWrapper ];

          # The binary go builds has no run path, so it is wrapped with the
          # libraries above.
          postInstall = lib.optionalString pkgs.stdenv.hostPlatform.isLinux ''
            wrapProgram $out/bin/wdbps \
              --prefix LD_LIBRARY_PATH : ${lib.makeLibraryPath (runtimeLibraries pkgs)}
          '';

          meta = {
            description = "Read PDF documents";
            mainProgram = "wdbps";
            platforms = lib.platforms.linux ++ lib.platforms.darwin;
          };
        };
    in
    {
      packages = forAllSystems (pkgs: {
        default = wdbps pkgs;
      });

      # `nix flake check` builds the reader and runs its tests.
      checks = self.packages;

      overlays.default = final: _prev: { wdbps = wdbps final; };

      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages = with pkgs; [
            # The version go.mod names.
            go_1_27
            gopls
            # staticcheck.
            go-tools
          ];

          # What `go run .` draws with: the shell lends the binary the
          # libraries.
          LD_LIBRARY_PATH = lib.makeLibraryPath (runtimeLibraries pkgs);
        };
      });

      formatter = forAllSystems (pkgs: pkgs.nixfmt);
    };
}
