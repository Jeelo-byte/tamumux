#!/usr/bin/env bash
# Generate a Homebrew Cask definition for a TamuMux GitHub Release (macOS arm64 .dmg).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"

usage() {
  echo "Usage: VERSION=<ver> DMG_SHA256=<sha> [REPO=owner/repo] [OUT=path] $0" >&2
  echo "   or: $0 <VERSION> <DMG_SHA256>" >&2
  exit 1
}

if [[ $# -ge 2 ]]; then
  VERSION="$1"
  DMG_SHA256="$2"
elif [[ -n "${VERSION:-}" && -n "${DMG_SHA256:-}" ]]; then
  :
else
  usage
fi

REPO="${REPO:-Jeelo-byte/tamumux}"
OUT="${OUT:-${SCRIPT_DIR}/tamumux.rb}"

if [[ ! "$DMG_SHA256" =~ ^[a-fA-F0-9]{64}$ ]]; then
  echo "DMG_SHA256 must be 64 hex characters" >&2
  exit 1
fi

DMG_SHA256="$(echo "$DMG_SHA256" | tr '[:upper:]' '[:lower:]')"
HOMEPAGE="https://github.com/${REPO}"

mkdir -p "$(dirname "$OUT")"

cat > "$OUT" <<'RUBY'
# Homebrew Cask for TamuMux @VERSION@ (generated; do not hand-edit in CI output).
cask "tamumux" do
  version "@VERSION@"
  sha256 "@DMG_SHA256@"

  url "https://github.com/@REPO@/releases/download/v#{version}/TamuMux-#{version}-macos-arm64.dmg",
      verified: "github.com/@REPO@/"

  name "TamuMux"
  desc "Per-user local TAMU gateway, CLI, TUI, and desktop manager"
  homepage "@HOMEPAGE@"

  app "TamuMux.app"

  binary "#{appdir}/TamuMux.app/Contents/Helpers/tamumux", target: "tamumux"
  binary "#{appdir}/TamuMux.app/Contents/Helpers/tamumuxd", target: "tamumuxd"

  caveats <<~EOS
    TamuMux macOS builds are ad-hoc signed (not Apple-notarized). After installing, clear
    the quarantine attribute once before first launch:

      xattr -dr com.apple.quarantine #{appdir}/TamuMux.app
      open #{appdir}/TamuMux.app

    Or open the app once and allow it under System Settings → Privacy & Security → Open Anyway.
  EOS

  zap trash: [
    "~/Library/Application Support/TamuMux",
    "~/Library/Preferences/com.tamumux.*",
    "~/Library/Logs/TamuMux",
    "~/Library/LaunchAgents/com.tamumux.daemon.plist",
  ]
end
RUBY

# Placeholders avoid bash interpreting `#` inside an unquoted heredoc as comments.
TMP="$(mktemp)"
sed \
  -e "s/@VERSION@/${VERSION}/g" \
  -e "s/@DMG_SHA256@/${DMG_SHA256}/g" \
  -e "s|@REPO@|${REPO}|g" \
  -e "s|@HOMEPAGE@|${HOMEPAGE}|g" \
  "$OUT" > "$TMP"
mv "$TMP" "$OUT"

echo "Wrote ${OUT}"