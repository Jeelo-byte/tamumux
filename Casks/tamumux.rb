# Homebrew Cask for TamuMux 2.2.4 (generated; do not hand-edit in CI output).
cask "tamumux" do
  version "2.2.4"
  sha256 "c81f0186fa64d8504d5faedd2532a1eb8f69f95bb064ccd06b7eeb3d31378c71"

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
