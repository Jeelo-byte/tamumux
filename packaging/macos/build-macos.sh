#!/usr/bin/env bash
# Native macOS arm64 packaging for TamuMux.
# Produces TamuMux.app, .dmg, .pkg, CLI tarball, optional LaunchAgent, and SHA256SUMS.
#
# APFS on macOS is case-insensitive by default, so Contents/MacOS/tamumux and
# Contents/MacOS/TamuMux would collide. The Wails GUI lives at
# Contents/MacOS/TamuMux; CLI/daemon/helper binaries live in Contents/Helpers/.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

VERSION="${VERSION:-2.0.0-dev}"
CHANNEL="${CHANNEL:-dev}"
UPDATE_REPO="${UPDATE_REPO:-}"
UPDATE_PUBLIC_KEY_HEX="${UPDATE_PUBLIC_KEY_HEX:-}"
PACKAGE_MANAGER="${PACKAGE_MANAGER:-dmg}"
COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo local)"
BUILD_DATE="$(date -u +"%Y-%m-%dT%H:%M:%SZ")"
DIST="$ROOT/dist/macos-arm64"
APP="$DIST/TamuMux.app"
OUT="$ROOT/dist"
HELPERS="$APP/Contents/Helpers"

if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "build-macos.sh must run on macOS" >&2
  exit 1
fi
if [[ "$(uname -m)" != "arm64" ]]; then
  echo "warning: expected arm64 host, got $(uname -m)" >&2
fi

mkdir -p "$DIST" "$OUT" "$APP/Contents/MacOS" "$APP/Contents/Resources" "$HELPERS" "$APP/Contents/PlugIns"

ldflags_for() {
  local pm="$1"
  local flags=(
    -s -w
    -X "github.com/jeelo-byte/tamumux/internal/version.Version=${VERSION}"
    -X "github.com/jeelo-byte/tamumux/internal/version.Commit=${COMMIT}"
    -X "github.com/jeelo-byte/tamumux/internal/version.BuildDate=${BUILD_DATE}"
    -X "github.com/jeelo-byte/tamumux/internal/version.Channel=${CHANNEL}"
    -X "github.com/jeelo-byte/tamumux/internal/version.PackageManager=${pm}"
  )
  if [[ -n "$UPDATE_REPO" ]]; then
    flags+=(-X "github.com/jeelo-byte/tamumux/internal/version.UpdateRepo=${UPDATE_REPO}")
  fi
  if [[ -n "$UPDATE_PUBLIC_KEY_HEX" ]]; then
    if [[ ${#UPDATE_PUBLIC_KEY_HEX} -ne 64 ]]; then
      echo "UPDATE_PUBLIC_KEY_HEX must be 64 hex characters" >&2
      exit 1
    fi
    flags+=(-X "github.com/jeelo-byte/tamumux/internal/version.UpdatePublicKeyHex=${UPDATE_PUBLIC_KEY_HEX}")
  fi
  echo "${flags[*]}"
}

if [[ -n "$UPDATE_PUBLIC_KEY_HEX" ]] && [[ ${#UPDATE_PUBLIC_KEY_HEX} -ne 64 ]]; then
  echo "UPDATE_PUBLIC_KEY_HEX must be 64 hex characters" >&2
  exit 1
fi

build_pkg() {
  local out="$1"
  local pkg="$2"
  local pm="${3:-$PACKAGE_MANAGER}"
  if [[ ! -d "$ROOT/${pkg#./}" ]]; then
    echo "skipping $pkg (not present yet)"
    return 0
  fi
  echo "building $pkg -> $out ($pm)"
  go build -trimpath -ldflags "$(ldflags_for "$pm")" -o "$out" "$pkg"
}

build_cli_helpers() {
  local dest="$1"
  local pm="$2"
  mkdir -p "$dest"
  build_pkg "$dest/tamumuxd" "./cmd/tamumuxd" "$pm"
  build_pkg "$dest/tamumux" "./cmd/tamumux" "$pm"
  build_pkg "$dest/tamumux-updater" "./cmd/tamumux-updater" "$pm"
}

# CLI/daemon/helpers go in Contents/Helpers so they cannot collide with the GUI.
build_cli_helpers "$HELPERS" "$PACKAGE_MANAGER"
if [[ -d "$ROOT/desktop" ]]; then
  echo "building desktop frontend + Wails macOS app..."
  if [[ -d "$ROOT/desktop/frontend" ]] && [[ ! -d "$ROOT/desktop/frontend/dist" ]]; then
    (cd "$ROOT/desktop/frontend" && npm ci && npm run build)
  fi
  CGO_ENABLED=1 CGO_LDFLAGS="${CGO_LDFLAGS:-} -framework UniformTypeIdentifiers" \
    go build -trimpath -tags desktop,production -ldflags "$(ldflags_for "$PACKAGE_MANAGER")" -o "$APP/Contents/MacOS/TamuMux" "./desktop"
else
  if [[ -x "$HELPERS/tamumux" ]]; then
    cp "$HELPERS/tamumux" "$APP/Contents/MacOS/TamuMux"
  fi
fi

if [[ -d "$ROOT/plugins/opencode-tamumux" ]]; then
  mkdir -p "$APP/Contents/PlugIns/opencode-tamumux"
  cp -R "$ROOT/plugins/opencode-tamumux/." "$APP/Contents/PlugIns/opencode-tamumux/"
fi

sed "s/TAMUMUX_VERSION/${VERSION}/g" "$ROOT/packaging/macos/Info.plist" > "$APP/Contents/Info.plist"
if [[ -f "$ROOT/assets/icon.icns" ]]; then
  cp "$ROOT/assets/icon.icns" "$APP/Contents/Resources/TamuMux.icns"
fi
if [[ -f "$ROOT/assets/icon.svg" ]]; then
  cp "$ROOT/assets/icon.svg" "$APP/Contents/Resources/icon.svg"
fi
cp "$ROOT/packaging/macos/com.tamumux.daemon.plist" "$APP/Contents/Resources/com.tamumux.daemon.plist"

SIGN_LABEL="adhoc-dev"
if [[ -n "${MACOS_DEVELOPER_ID:-}" ]]; then
  codesign --force --deep --options runtime --sign "$MACOS_DEVELOPER_ID" "$APP"
  SIGN_LABEL="developer-id"
else
  echo "Developer ID credentials absent; applying ad-hoc signature and labeling this a development build."
  codesign --force --deep --sign - "$APP"
  cat > "$DIST/DEVELOPMENT_BUILD.txt" <<EOF
This TamuMux macOS build is ad-hoc signed for development.
It is not notarized. Gatekeeper may require right-click Open.
Production releases must be signed with a Developer ID and notarized.
EOF
fi
codesign --verify --deep --strict "$APP"

DMG_STAGE="$DIST/dmgroot"
rm -rf "$DMG_STAGE"
mkdir -p "$DMG_STAGE"
ditto "$APP" "$DMG_STAGE/TamuMux.app"
ln -s /Applications "$DMG_STAGE/Applications"

DMG="$OUT/TamuMux-${VERSION}-macos-arm64.dmg"
rm -f "$DMG"
hdiutil create -volname "TamuMux" -srcfolder "$DMG_STAGE" -ov -format UDZO "$DMG"

PKG_ROOT="$DIST/pkgroot"
rm -rf "$PKG_ROOT"
mkdir -p "$PKG_ROOT/Applications"
cp -R "$APP" "$PKG_ROOT/Applications/TamuMux.app"
COMPONENT="$DIST/TamuMux-component.pkg"
pkgbuild --root "$PKG_ROOT" --identifier com.tamumux.desktop --version "$VERSION" --install-location / "$COMPONENT"
PRODUCT="$OUT/TamuMux-${VERSION}-macos-arm64.pkg"
productbuild --package "$COMPONENT" "$PRODUCT"

# Build standalone CLI helpers directly into $CLI_DIR so the signed $APP bundle
# is never modified after codesign and the CLI tarball never contains the GUI.
CLI_DIR="$DIST/cli"
rm -rf "$CLI_DIR"
mkdir -p "$CLI_DIR"
build_cli_helpers "$CLI_DIR" "standalone"
if [[ -d "$ROOT/plugins/opencode-tamumux" ]]; then
  mkdir -p "$CLI_DIR/plugins"
  cp -R "$ROOT/plugins/opencode-tamumux" "$CLI_DIR/plugins/"
fi
TAR="$OUT/TamuMux-${VERSION}-macos-arm64-cli.tar.gz"
tar -C "$CLI_DIR" -czf "$TAR" .

LAUNCH_AGENTS="$DIST/LaunchAgents"
mkdir -p "$LAUNCH_AGENTS"
cp "$ROOT/packaging/macos/com.tamumux.daemon.plist" "$LAUNCH_AGENTS/com.tamumux.daemon.plist"

SUMS="$OUT/SHA256SUMS-macos.txt"
: > "$SUMS"
for f in "$DMG" "$PRODUCT" "$TAR"; do
  hash="$(shasum -a 256 "$f" | awk '{print $1}')"
  echo "$hash  $(basename "$f")" >> "$SUMS"
done

echo "macOS packaging complete ($SIGN_LABEL)"
echo "  $DMG"
echo "  $PRODUCT"
echo "  $TAR"
echo "  $SUMS"
