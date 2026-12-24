# Maintainer Release, Signing & Verification Guide

This document explains how maintainers generate signing keys, configure GitHub Actions release secrets and variables, sign native packages, and verify artifacts across Windows, macOS, and Linux.

## 1. Ed25519 Release Manifest Trust Setup

TamuMux verifies release manifests with a build-time pinned Ed25519 public key (`github.com/jeelo-byte/tamumux/internal/version.UpdatePublicKeyHex`). Test keys MUST NEVER be shipped in release binaries.

```bash
# Generate an offline Ed25519 release keypair using tamumux-updater
tamumux-updater --keygen
# Outputs:
#   Public key (64 hex chars) -> store in GitHub repository variable UPDATE_PUBLIC_KEY_HEX
#   Private seed (hex)        -> store in GitHub protected 'release' environment secret RELEASE_ED25519_PRIVATE_KEY
```

Configure the keypair in GitHub Actions as used by [`.github/workflows/release.yml`](../.github/workflows/release.yml):
- **Repository Variable** `UPDATE_PUBLIC_KEY_HEX` (`vars.UPDATE_PUBLIC_KEY_HEX`): 64-character hex Ed25519 public key stamped into Windows, macOS, and Linux release binaries via `-ldflags` during build jobs. Public keys are non-secret and must be readable by the build matrix jobs.
- **Protected Environment Secret** `RELEASE_ED25519_PRIVATE_KEY` (`secrets.RELEASE_ED25519_PRIVATE_KEY` inside the protected `release` environment, restricted to version tags `v*` and NEVER exposed to PR workflows): Hex-encoded Ed25519 private key seed used strictly by the `publish` job to sign `release-manifest.json`.

`.github/workflows/release.yml` derives `UpdateRepo` from `${{ github.repository }}` automatically and gates production manifest signing cleanly if either value is absent.

## 2. Windows Code Signing (Authenticode)

Local/CI development builds are unsigned and clearly labeled `2.0.0-dev` / `Channel=dev`. For production Windows releases with Authenticode:

1. Obtain an EV or OV Authenticode code signing certificate (or Azure Trusted Signing / SignPath).
2. Store signing credentials strictly in the protected `release` environment (never in PR runs).
3. Sign all bundled binaries (`tamumuxd.exe`, `tamumux.exe`, `tamumux-desktop.exe`, `tamumux-updater.exe`) **before** compiling `packaging/windows/tamumux.iss`, then sign the resulting `TamuMux-Setup-<version>-windows-amd64.exe` with RFC 3161 timestamping:
   ```powershell
   signtool sign /fd SHA256 /tr http://timestamp.digicert.com /td SHA256 /sha1 <THUMBPRINT> dist\windows-amd64\*.exe
   signtool sign /fd SHA256 /tr http://timestamp.digicert.com /td SHA256 /sha1 <THUMBPRINT> dist\TamuMux-Setup-*.exe
   signtool verify /pa /v dist\TamuMux-Setup-*.exe
   ```

The `publish` job also generates WinGet 1.6+ split manifests via `packaging/winget/generate-manifests.sh` and attaches `winget-manifests-<version>.tar.gz` to each release.

## 3. macOS Signing & Notarization

Without `MACOS_DEVELOPER_ID`, `packaging/macos/build-macos.sh` applies an ad-hoc signature (`codesign --sign -`) and writes `DEVELOPMENT_BUILD.txt`. For Apple-notarized production macOS releases:

1. Export your **Developer ID Application** and **Developer ID Installer** certificates into the protected `release` environment.
2. Build and sign with Hardened Runtime:
   ```bash
   MACOS_DEVELOPER_ID="Developer ID Application: Your Org (TEAMID)" \
   VERSION=2.2.0 CHANNEL=stable \
   UPDATE_REPO=Jeelo-byte/tamumux \
   UPDATE_PUBLIC_KEY_HEX=<64-hex> \
   bash packaging/macos/build-macos.sh
   ```
3. Sign the `.pkg` with `productsign` and submit both `.dmg` and `.pkg` to Apple notarization:
   ```bash
   xcrun notarytool submit dist/TamuMux-2.2.0-macos-arm64.dmg --keychain-profile "notary-profile" --wait
   xcrun stapler staple dist/TamuMux-2.2.0-macos-arm64.dmg
   spctl --assess --type open --context context:primary-signature -vv dist/TamuMux-2.2.0-macos-arm64.dmg
   ```

The `publish` job also generates a release-matched Homebrew Cask (`tamumux.rb`) via `packaging/homebrew/generate-cask.sh` using the `.dmg` SHA-256.

## 4. Linux Package Verification

Build native Linux artifacts (`.deb`, `.AppImage` / `.AppDir.tar.gz`, and headless CLI `.tar.gz`) on Ubuntu x64:
```bash
VERSION=2.2.0 CHANNEL=stable bash packaging/linux/build-linux.sh
```

In CI, `.github/workflows/release.yml` downloads a SHA-256-pinned `appimagetool` (`1.9.1`) and runs with `APPIMAGE_EXTRACT_AND_RUN=1` to produce an executable `TamuMux-<version>-linux-amd64.AppImage`.

Verify `.deb` metadata, contents, and checksums:
```bash
dpkg-deb --info dist/tamumux_2.2.0_amd64.deb
dpkg-deb --contents dist/tamumux_2.2.0_amd64.deb
sha256sum -c dist/SHA256SUMS-linux.txt
```

## 5. Cutting a Release

1. Update `CHANGELOG.md` and ensure `go vet ./...`, `go test -race ./...`, `desktop/frontend` tests, and `plugins/opencode-tamumux` tests pass.
2. Tag the verified commit: `git tag -a v2.2.0 -m "TamuMux v2.2.0"` and push the tag (`git push origin v2.2.0`).
3. Verify the GitHub Release includes signed `release-manifest.json`, `SHA256SUMS.txt`, `tamumux.rb`, `winget-manifests-<version>.tar.gz`, and all native platform packages.

If GitHub cancels the macOS job before assigning a runner, run the **Release** workflow from `master` with the existing tag. Select `macos-15-intel` if the Apple Silicon runners are unavailable. The workflow cross-compiles for Apple Silicon, verifies the packaged architecture and uses the standard signing and publishing steps.

```bash
gh workflow run release.yml --ref master -f release_tag=v2.2.4 -f macos_runner=macos-15-intel
```
