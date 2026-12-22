# Maintainer Release, Signing & Verification Guide

This document explains how maintainers generate signing keys, configure GitHub Actions release secrets, sign native packages, and verify artifacts across Windows, macOS, and Linux.

## 1. Ed25519 Release Manifest Trust Setup

TamuMux verifies release manifests with a build-time pinned Ed25519 public key (`github.com/jeelo-byte/tamumux/internal/version.UpdatePublicKeyHex`). Test keys MUST NEVER be shipped in release binaries.

```bash
# Generate an offline Ed25519 release keypair using tamumux-updater
tamumux-updater --keygen
# Outputs:
#   Public key (64 hex chars) -> store in GitHub protected release secret UPDATE_PUBLIC_KEY_HEX
#   Private seed (hex)        -> store in GitHub protected release secret RELEASE_ED25519_PRIVATE_KEY
```

Configure both secrets in a **protected GitHub Environment** named `release` (restricted to protected version tags `v*`, NEVER exposed to PR workflows):
- `RELEASE_ED25519_PRIVATE_KEY`: Hex-encoded Ed25519 private key seed used by `.github/workflows/release.yml` to sign `release-manifest.json`.
- `UPDATE_PUBLIC_KEY_HEX`: 64-character hex Ed25519 public key stamped into release binaries via `-ldflags`.

Notice `.github/workflows/release.yml` derives `UpdateRepo` from `${{ github.repository }}` automatically and gates production manifest signing cleanly if secrets are absent.

## 2. Windows Code Signing (Authenticode)

Local/CI development builds are unsigned and clearly labeled `2.0.0-dev` / `Channel=dev`. For production Windows releases:

1. Obtain an EV or OV Authenticode code signing certificate (or Azure Trusted Signing / SignPath).
2. Store signing credentials strictly in the protected `release` environment (never in PR runs).
3. Sign all bundled binaries (`tamumuxd.exe`, `tamumux.exe`, `tamumux-desktop.exe`, `tamumux-updater.exe`) **before** compiling `packaging/windows/tamumux.iss`, then sign the resulting `TamuMux-Setup-<version>-windows-amd64.exe` with RFC 3161 timestamping:
   ```powershell
   signtool sign /fd SHA256 /tr http://timestamp.digicert.com /td SHA256 /sha1 <THUMBPRINT> dist\windows-amd64\*.exe
   signtool sign /fd SHA256 /tr http://timestamp.digicert.com /td SHA256 /sha1 <THUMBPRINT> dist\TamuMux-Setup-*.exe
   signtool verify /pa /v dist\TamuMux-Setup-*.exe
   ```

## 3. macOS Signing & Notarization

Without `MACOS_DEVELOPER_ID`, `packaging/macos/build-macos.sh` applies an ad-hoc signature (`codesign --sign -`) and writes `DEVELOPMENT_BUILD.txt`. For production macOS releases:

1. Export your **Developer ID Application** and **Developer ID Installer** certificates into the protected `release` environment.
2. Build and sign with Hardened Runtime:
   ```bash
   MACOS_DEVELOPER_ID="Developer ID Application: Your Org (TEAMID)" \
   VERSION=2.0.0 CHANNEL=stable \
   UPDATE_REPO=Jeelo-byte/tamumux \
   UPDATE_PUBLIC_KEY_HEX=<64-hex> \
   bash packaging/macos/build-macos.sh
   ```
3. Sign the `.pkg` with `productsign` and submit both `.dmg` and `.pkg` to Apple notarization:
   ```bash
   xcrun notarytool submit dist/TamuMux-2.0.0-macos-arm64.dmg --keychain-profile "notary-profile" --wait
   xcrun stapler staple dist/TamuMux-2.0.0-macos-arm64.dmg
   spctl --assess --type open --context context:primary-signature -vv dist/TamuMux-2.0.0-macos-arm64.dmg
   ```

## 4. Linux Package Verification

Build native Linux artifacts on Ubuntu x64:
```bash
VERSION=2.0.0 CHANNEL=stable bash packaging/linux/build-linux.sh
```

Verify `.deb` metadata, contents, and checksums:
```bash
dpkg-deb --info dist/tamumux_2.0.0_amd64.deb
dpkg-deb --contents dist/tamumux_2.0.0_amd64.deb
sha256sum -c dist/SHA256SUMS-linux.txt
```

## 5. Cutting a Release

1. Ensure `go test -race ./...`, `desktop/frontend` tests, and `plugins/opencode-tamumux` tests pass on all target OS runners.
2. Tag the verified commit: `git tag -a v2.0.0 -m "TamuMux v2.0.0"` and push the tag when authorized.
3. Verify the generated `release-manifest.json`, `SHA256SUMS.txt`, and native installers on each target OS.
