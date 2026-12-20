{
  description = "Gitomat (gm) — minimal FOSS SDLC software-factory CLI and orchestrator";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";
  };

  outputs = { self, nixpkgs }:
    let
      systems = [ "x86_64-linux" "aarch64-linux" "x86_64-darwin" "aarch64-darwin" ];
      forAllSystems = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
    in
    {
      packages = forAllSystems (pkgs: {
        default = pkgs.buildGoModule {
          pname = "gm";
          version = "0.1.0-dev";
          src = ./.;
          subPackages = [ "cmd/gm" ];
          env.CGO_ENABLED = 0;
          # Replace with the hash reported by the first `nix build`.
          vendorHash = pkgs.lib.fakeHash;
          nativeCheckInputs = [ pkgs.git ];
        };
      });

      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages = with pkgs; [
            go
            golangci-lint
          ];
        };
      });
    };
}
