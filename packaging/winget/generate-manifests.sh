#!/usr/bin/env bash
# Generate WinGet 1.6+ split manifests for the TamuMux Inno Setup installer.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"

usage() {
  echo "Usage: VERSION=<ver> INSTALLER_SHA256=<sha> [REPO=owner/repo] [OUT_DIR=dir] $0" >&2
  echo "   or: $0 <VERSION> <INSTALLER_SHA256>" >&2
  exit 1
}

if [[ $# -ge 2 ]]; then
  VERSION="$1"
  INSTALLER_SHA256="$2"
elif [[ -n "${VERSION:-}" && -n "${INSTALLER_SHA256:-}" ]]; then
  :
else
  usage
fi

REPO="${REPO:-Jeelo-byte/tamumux}"
OUT_DIR="${OUT_DIR:-${SCRIPT_DIR}/rendered}"
PACKAGE_ID="Jeelo-byte.TamuMux"
INSTALLER_NAME="TamuMux-Setup-${VERSION}-windows-amd64.exe"
PACKAGE_URL="https://github.com/${REPO}/releases/download/v${VERSION}/${INSTALLER_NAME}"
RELEASE_NOTES_URL="https://github.com/${REPO}/releases/tag/v${VERSION}"
PUBLISHER="Jeelo-byte"

if [[ ! "$INSTALLER_SHA256" =~ ^[a-fA-F0-9]{64}$ ]]; then
  echo "INSTALLER_SHA256 must be 64 hex characters" >&2
  exit 1
fi
INSTALLER_SHA256="$(echo "$INSTALLER_SHA256" | tr '[:upper:]' '[:lower:]')"

mkdir -p "$OUT_DIR"

cat > "${OUT_DIR}/${PACKAGE_ID}.yaml" <<YAML
# Generated WinGet version manifest for TamuMux ${VERSION}
PackageIdentifier: ${PACKAGE_ID}
PackageVersion: ${VERSION}
DefaultLocale: en-US
ManifestType: version
ManifestVersion: 1.6.0
Installers:
  - Architecture: x64
    InstallerType: inno
    Scope: user
    InstallerUrl: ${PACKAGE_URL}
    InstallerSha256: ${INSTALLER_SHA256}
YAML

cat > "${OUT_DIR}/${PACKAGE_ID}.installer.yaml" <<YAML
# Generated WinGet installer manifest for TamuMux ${VERSION}
PackageIdentifier: ${PACKAGE_ID}
PackageVersion: ${VERSION}
InstallerType: inno
Scope: user
InstallModes:
  - interactive
  - silent
  - silentWithProgress
InstallerSwitches:
  Silent: /VERYSILENT /NORESTART
  SilentWithProgress: /SILENT /NORESTART
  Interactive: /NORESTART
UpgradeBehavior: install
Installers:
  - Architecture: x64
    InstallerUrl: ${PACKAGE_URL}
    InstallerSha256: ${INSTALLER_SHA256}
ManifestType: installer
ManifestVersion: 1.6.0
YAML

cat > "${OUT_DIR}/${PACKAGE_ID}.locale.en-US.yaml" <<YAML
# Generated WinGet default locale manifest for TamuMux ${VERSION}
PackageIdentifier: ${PACKAGE_ID}
PackageVersion: ${VERSION}
PackageLocale: en-US
Publisher: ${PUBLISHER}
PublisherUrl: https://github.com/${REPO}
PublisherSupportUrl: https://github.com/${REPO}/issues
PackageName: TamuMux
PackageUrl: ${PACKAGE_URL}
License: MIT
LicenseUrl: https://github.com/${REPO}/blob/master/LICENSE
ShortDescription: Per-user local TAMU gateway, CLI, TUI, and desktop manager
Description: |-
  TamuMux is a per-user OpenAI-compatible gateway with budget accounting, OS vault
  storage, and optional desktop, CLI, and TUI clients for Windows, macOS, and Linux.
Moniker: tamumux
Tags:
  - gateway
  - openai
  - cli
ReleaseNotes: TamuMux ${VERSION}
ReleaseNotesUrl: ${RELEASE_NOTES_URL}
ManifestType: defaultLocale
ManifestVersion: 1.6.0
YAML

ARCHIVE_PARENT="$(cd "$OUT_DIR/.." && pwd)"
ARCHIVE="${ARCHIVE_PARENT}/winget-manifests-${VERSION}.tar.gz"
tar -C "$OUT_DIR" -czf "$ARCHIVE" \
  "${PACKAGE_ID}.yaml" \
  "${PACKAGE_ID}.installer.yaml" \
  "${PACKAGE_ID}.locale.en-US.yaml"

echo "Wrote manifests in ${OUT_DIR}"
echo "Wrote ${ARCHIVE}"