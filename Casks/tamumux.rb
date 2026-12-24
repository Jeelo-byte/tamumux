# Homebrew Cask for TamuMux 2.3.1 (generated; do not hand-edit in CI output).
cask "tamumux" do
  version "2.3.1"
  sha256 "13ccc879749f7420e78113600a0e23703754d692584b5052ddc7fddf42cafa50"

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
