#!/usr/bin/env bash
# Native Linux x64 packaging for TamuMux.
# Produces .deb, AppImage directory/bundle, headless CLI tarball, and SHA256SUMS.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

VERSION="${VERSION:-2.0.0-dev}"
CHANNEL="${CHANNEL:-dev}"
UPDATE_REPO="${UPDATE_REPO:-}"
UPDATE_PUBLIC_KEY_HEX="${UPDATE_PUBLIC_KEY_HEX:-}"
PACKAGE_MANAGER="${PACKAGE_MANAGER:-standalone}"
COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo local)"
BUILD_DATE="$(date -u +"%Y-%m-%dT%H:%M:%SZ")"
DIST="$ROOT/dist/linux-amd64"
OUT="$ROOT/dist"
ARCH="amd64"

if [[ "$(uname -s)" != "Linux" ]]; then
  echo "build-linux.sh must run on Linux" >&2
  exit 1
fi

mkdir -p "$DIST" "$OUT"

LDFLAGS=(
  -s -w
  -X "github.com/jeelo-byte/tamumux/internal/version.Version=${VERSION}"
  -X "github.com/jeelo-byte/tamumux/internal/version.Commit=${COMMIT}"
  -X "github.com/jeelo-byte/tamumux/internal/version.BuildDate=${BUILD_DATE}"
  -X "github.com/jeelo-byte/tamumux/internal/version.Channel=${CHANNEL}"
)
if [[ -n "$UPDATE_REPO" ]]; then
  LDFLAGS+=(-X "github.com/jeelo-byte/tamumux/internal/version.UpdateRepo=${UPDATE_REPO}")
fi
if [[ -n "$UPDATE_PUBLIC_KEY_HEX" ]]; then
  if [[ ${#UPDATE_PUBLIC_KEY_HEX} -ne 64 ]]; then
    echo "UPDATE_PUBLIC_KEY_HEX must be 64 hex characters" >&2
    exit 1
  fi
  LDFLAGS+=(-X "github.com/jeelo-byte/tamumux/internal/version.UpdatePublicKeyHex=${UPDATE_PUBLIC_KEY_HEX}")
fi

build_pkg() {
  local out="$1"
  local pkg="$2"
  local pm="$3"
  if [[ ! -d "$ROOT/${pkg#./}" ]]; then
    echo "skipping $pkg (not present yet)"
    return 0
  fi
  local flags="${LDFLAGS[*]} -X github.com/jeelo-byte/tamumux/internal/version.PackageManager=${pm}"
  echo "building $pkg -> $out ($pm)"
  go build -trimpath -ldflags "$flags" -o "$out" "$pkg"
}

BINDIR="$DIST/bin"
mkdir -p "$BINDIR"
build_pkg "$BINDIR/tamumuxd" "./cmd/tamumuxd" "standalone"
build_pkg "$BINDIR/tamumux" "./cmd/tamumux" "standalone"
build_pkg "$BINDIR/tamumux-updater" "./cmd/tamumux-updater" "standalone"
if [[ -d "$ROOT/desktop" ]] && pkg-config --exists webkit2gtk-4.1 2>/dev/null; then
  CGO_ENABLED=1 go build -trimpath -tags desktop,production,webkit2_41 -ldflags "${LDFLAGS[*]} -X github.com/jeelo-byte/tamumux/internal/version.PackageManager=standalone" -o "$BINDIR/tamumux-desktop" "./desktop"
elif [[ -d "$ROOT/desktop" ]] && pkg-config --exists webkit2gtk-4.0 2>/dev/null; then
  CGO_ENABLED=1 go build -trimpath -tags desktop,production -ldflags "${LDFLAGS[*]} -X github.com/jeelo-byte/tamumux/internal/version.PackageManager=standalone" -o "$BINDIR/tamumux-desktop" "./desktop"
else
  echo "note: webkit2gtk-4.0/4.1 dev headers absent; skipping native Linux desktop binary (CLI/daemon still built)"
fi

# Headless CLI + daemon archive
CLI="$DIST/cli"
rm -rf "$CLI"
mkdir -p "$CLI/plugins"
cp "$BINDIR/tamumux" "$BINDIR/tamumuxd" "$BINDIR/tamumux-updater" "$CLI/" 2>/dev/null || true
if [[ -d "$ROOT/plugins/opencode-tamumux" ]]; then
  cp -R "$ROOT/plugins/opencode-tamumux" "$CLI/plugins/"
fi
TAR="$OUT/TamuMux-${VERSION}-linux-amd64-cli.tar.gz"
tar -C "$CLI" -czf "$TAR" .

# Debian package
DEBROOT="$DIST/deb"
rm -rf "$DEBROOT"
mkdir -p "$DEBROOT/DEBIAN" \
  "$DEBROOT/usr/bin" \
  "$DEBROOT/usr/share/applications" \
  "$DEBROOT/usr/share/icons/hicolor/256x256/apps" \
  "$DEBROOT/usr/share/icons/hicolor/512x512/apps" \
  "$DEBROOT/usr/share/icons/hicolor/scalable/apps" \
  "$DEBROOT/usr/share/tamumux/plugins" \
  "$DEBROOT/usr/lib/systemd/user" \
  "$DEBROOT/usr/share/doc/tamumux"

DEB_LDFLAGS_PM="deb"
build_pkg "$DEBROOT/usr/bin/tamumuxd" "./cmd/tamumuxd" "$DEB_LDFLAGS_PM"
build_pkg "$DEBROOT/usr/bin/tamumux" "./cmd/tamumux" "$DEB_LDFLAGS_PM"
build_pkg "$DEBROOT/usr/bin/tamumux-updater" "./cmd/tamumux-updater" "$DEB_LDFLAGS_PM"
if [[ -x "$BINDIR/tamumux-desktop" ]]; then
  cp "$BINDIR/tamumux-desktop" "$DEBROOT/usr/bin/tamumux-desktop"
fi
if [[ -d "$ROOT/plugins/opencode-tamumux" ]]; then
  cp -R "$ROOT/plugins/opencode-tamumux" "$DEBROOT/usr/share/tamumux/plugins/"
fi
cp "$ROOT/packaging/linux/tamumux.desktop" "$DEBROOT/usr/share/applications/tamumux.desktop"
if [[ -f "$ROOT/assets/icon.svg" ]]; then
  cp "$ROOT/assets/icon.svg" "$DEBROOT/usr/share/icons/hicolor/scalable/apps/tamumux.svg"
fi
if [[ -f "$ROOT/assets/icon-512.png" ]]; then
  cp "$ROOT/assets/icon-512.png" "$DEBROOT/usr/share/icons/hicolor/512x512/apps/tamumux.png"
fi
if [[ -f "$ROOT/assets/icon-256.png" ]]; then
  cp "$ROOT/assets/icon-256.png" "$DEBROOT/usr/share/icons/hicolor/256x256/apps/tamumux.png"
fi
cp "$ROOT/packaging/linux/tamumuxd.service" "$DEBROOT/usr/lib/systemd/user/tamumuxd.service"
install -m 0755 "$ROOT/packaging/linux/deb-postinst" "$DEBROOT/DEBIAN/postinst"
install -m 0755 "$ROOT/packaging/linux/deb-prerm" "$DEBROOT/DEBIAN/prerm"
install -m 0755 "$ROOT/packaging/linux/deb-postrm" "$DEBROOT/DEBIAN/postrm"

DEB_DEPENDS="libc6"
if [[ -e "$DEBROOT/usr/bin/tamumux-desktop" ]]; then
  GTK_DEP="libgtk-3-0"
  WEBKIT_DEP="libwebkit2gtk-4.1-0 | libwebkit2gtk-4.0-37"
  LINKED=""
  if command -v ldd >/dev/null 2>&1; then
    LINKED="$(ldd "$DEBROOT/usr/bin/tamumux-desktop" 2>/dev/null || true)"
  elif command -v readelf >/dev/null 2>&1; then
    LINKED="$(readelf -d "$DEBROOT/usr/bin/tamumux-desktop" 2>/dev/null || true)"
  fi
  if [[ "$LINKED" == *"libwebkit2gtk-4.1.so"* ]]; then
    WEBKIT_DEP="libwebkit2gtk-4.1-0"
  elif [[ "$LINKED" == *"libwebkit2gtk-4.0.so"* ]]; then
    WEBKIT_DEP="libwebkit2gtk-4.0-37"
  fi
  DEB_DEPENDS="libc6, ${GTK_DEP}, ${WEBKIT_DEP}"
fi

cat > "$DEBROOT/DEBIAN/control" <<EOF
Package: tamumux
Version: ${VERSION}
Section: utils
Priority: optional
Architecture: ${ARCH}
Maintainer: TamuMux Maintainers <noreply@tamumux.local>
Depends: ${DEB_DEPENDS}
Description: TamuMux local TAMU gateway, CLI, and desktop manager
 Per-user OpenAI-compatible gateway with budget accounting, OS vault storage,
 and optional desktop/TUI clients. User data lives outside the package tree.
EOF

DEB="$OUT/tamumux_${VERSION}_${ARCH}.deb"
if command -v dpkg-deb >/dev/null 2>&1; then
  dpkg-deb --build --root-owner-group "$DEBROOT" "$DEB"
else
  echo "dpkg-deb not found; Debian package was staged at $DEBROOT but not built" >&2
fi

# AppImage directory / bundle
APPDIR="$DIST/TamuMux.AppDir"
rm -rf "$APPDIR"
mkdir -p "$APPDIR/usr/bin" "$APPDIR/usr/share/applications" "$APPDIR/usr/share/icons/hicolor/256x256/apps" "$APPDIR/usr/share/icons/hicolor/512x512/apps" "$APPDIR/usr/share/icons/hicolor/scalable/apps" "$APPDIR/usr/share/tamumux/plugins"
build_pkg "$APPDIR/usr/bin/tamumuxd" "./cmd/tamumuxd" "appimage"
build_pkg "$APPDIR/usr/bin/tamumux" "./cmd/tamumux" "appimage"
build_pkg "$APPDIR/usr/bin/tamumux-updater" "./cmd/tamumux-updater" "appimage"
if [[ -x "$BINDIR/tamumux-desktop" ]]; then
  cp "$BINDIR/tamumux-desktop" "$APPDIR/usr/bin/tamumux-desktop"
fi
cp "$ROOT/packaging/linux/AppRun" "$APPDIR/AppRun"
chmod +x "$APPDIR/AppRun"
cp "$ROOT/packaging/linux/tamumux.desktop" "$APPDIR/tamumux.desktop"
cp "$ROOT/packaging/linux/tamumux.desktop" "$APPDIR/usr/share/applications/tamumux.desktop"
if [[ -f "$ROOT/assets/icon.svg" ]]; then
  cp "$ROOT/assets/icon.svg" "$APPDIR/tamumux.svg"
  cp "$ROOT/assets/icon.svg" "$APPDIR/usr/share/icons/hicolor/scalable/apps/tamumux.svg"
fi
if [[ -f "$ROOT/assets/icon-512.png" ]]; then
  cp "$ROOT/assets/icon-512.png" "$APPDIR/usr/share/icons/hicolor/512x512/apps/tamumux.png"
fi
if [[ -f "$ROOT/assets/icon-256.png" ]]; then
  cp "$ROOT/assets/icon-256.png" "$APPDIR/tamumux.png"
  cp "$ROOT/assets/icon-256.png" "$APPDIR/.DirIcon"
  cp "$ROOT/assets/icon-256.png" "$APPDIR/usr/share/icons/hicolor/256x256/apps/tamumux.png"
fi
if [[ -d "$ROOT/plugins/opencode-tamumux" ]]; then
  cp -R "$ROOT/plugins/opencode-tamumux" "$APPDIR/usr/share/tamumux/plugins/"
fi

APPIMAGE="$OUT/TamuMux-${VERSION}-linux-amd64.AppImage"
APPIMAGE_DIR_TAR="$OUT/TamuMux-${VERSION}-linux-amd64.AppDir.tar.gz"
tar -C "$DIST" -czf "$APPIMAGE_DIR_TAR" TamuMux.AppDir

run_appimagetool() {
  local tool="$1"
  local extract_run="${APPIMAGE_EXTRACT_AND_RUN:-}"
  if [[ "$tool" == *.AppImage ]]; then
    chmod +x "$tool"
    if [[ -n "$extract_run" && "$extract_run" != "0" ]]; then
      APPIMAGE_EXTRACT_AND_RUN=1 ARCH=x86_64 "$tool" "$APPDIR" "$APPIMAGE"
    else
      ARCH=x86_64 "$tool" "$APPDIR" "$APPIMAGE"
    fi
  else
    ARCH=x86_64 "$tool" "$APPDIR" "$APPIMAGE"
  fi
}

APPIMAGE_BUILT=0
if [[ -n "${APPIMAGETOOL:-}" && -f "$APPIMAGETOOL" ]]; then
  run_appimagetool "$APPIMAGETOOL"
  APPIMAGE_BUILT=1
elif command -v appimagetool >/dev/null 2>&1; then
  run_appimagetool appimagetool
  APPIMAGE_BUILT=1
fi

if [[ "$APPIMAGE_BUILT" -eq 0 ]]; then
  echo "appimagetool not found; wrote AppDir bundle $APPIMAGE_DIR_TAR"
  echo "Set APPIMAGETOOL to appimagetool-x86_64.AppImage (with APPIMAGE_EXTRACT_AND_RUN=1 on headless CI) to produce ${APPIMAGE}"
  rm -rf "$OUT/TamuMux.AppDir"
  cp -R "$APPDIR" "$OUT/TamuMux.AppDir"
fi

SUMS="$OUT/SHA256SUMS-linux.txt"
: > "$SUMS"
for f in "$TAR" "$APPIMAGE_DIR_TAR"; do
  if [[ -f "$f" ]]; then
    hash="$(sha256sum "$f" | awk '{print $1}')"
    echo "$hash  $(basename "$f")" >> "$SUMS"
  fi
done
if [[ -f "$DEB" ]]; then
  hash="$(sha256sum "$DEB" | awk '{print $1}')"
  echo "$hash  $(basename "$DEB")" >> "$SUMS"
fi
if [[ -f "$APPIMAGE" ]]; then
  hash="$(sha256sum "$APPIMAGE" | awk '{print $1}')"
  echo "$hash  $(basename "$APPIMAGE")" >> "$SUMS"
fi

echo "Linux packaging complete"
echo "  $TAR"
[[ -f "$DEB" ]] && echo "  $DEB"
echo "  $APPIMAGE_DIR_TAR"
[[ -f "$APPIMAGE" ]] && echo "  $APPIMAGE"
echo "  $SUMS"
