# Template Homebrew Cask for TamuMux. Regenerate for each release with:
#   packaging/homebrew/generate-cask.sh VERSION DMG_SHA256
#
# Example (replace sha256 with the macOS arm64 .dmg from the GitHub Release):
#   ./packaging/homebrew/generate-cask.sh 2.0.0 <dmg-sha256>
cask "tamumux" do
  version "2.0.0-dev"
  sha256 "0000000000000000000000000000000000000000000000000000000000000000"

  url "https://github.com/Jeelo-byte/tamumux/releases/download/v#{version}/TamuMux-#{version}-macos-arm64.dmg",
      verified: "github.com/Jeelo-byte/tamumux/"

  name "TamuMux"
  desc "Per-user local TAMU gateway, CLI, TUI, and desktop manager"
  homepage "https://github.com/Jeelo-byte/tamumux"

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