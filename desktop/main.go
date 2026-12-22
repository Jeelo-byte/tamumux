// Command TamuMux is the native Wails v2 desktop GUI for the shared tamumuxd service.
//
// Build (runnable, embedded assets):
//
//	cd desktop/frontend && npm install && npm run build
//	go build -tags desktop,production -ldflags "-H windowsgui" -o TamuMux.exe ./desktop
//
// Isolated smoke tests / screenshots: TamuMux.exe --profile gui-smoke
// (or TAMUMUX_PROFILE / TAMUMUX_HOME environment variables).
package main

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"os"
	"strings"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	"github.com/wailsapp/wails/v2/pkg/options/windows"

	"github.com/jeelo-byte/tamumux/internal/config"
	"github.com/jeelo-byte/tamumux/internal/version"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/appicon.png
var appIcon []byte

// parseProfile extracts --profile/-profile (space or '=' form) and ignores any other
// arguments so Wails dev-mode flags never break startup.
func parseProfile(args []string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		for _, p := range []string{"--profile", "-profile"} {
			if a == p && i+1 < len(args) {
				return args[i+1]
			}
			if strings.HasPrefix(a, p+"=") {
				return strings.TrimPrefix(a, p+"=")
			}
		}
	}
	return ""
}

func main() {
	profile := parseProfile(os.Args[1:])
	if profile != "" {
		// Propagate so an on-demand tamumuxd start uses the same isolated profile.
		_ = os.Setenv("TAMUMUX_PROFILE", profile)
	}
	paths, err := config.ResolvePaths(profile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tamumux desktop: resolve profile paths:", err)
		os.Exit(1)
	}

	app := NewApp(paths)
	sum := sha256.Sum256([]byte(strings.ToLower(paths.RootDir)))

	err = wails.Run(&options.App{
		Title:            windowTitle(paths.Profile),
		Width:            1320,
		Height:           860,
		MinWidth:         980,
		MinHeight:        660,
		BackgroundColour: &options.RGBA{R: 14, G: 16, B: 20, A: 255},
		AssetServer:      &assetserver.Options{Assets: assets},
		Menu:             app.buildMenu(),
		OnStartup:        app.startup,
		OnBeforeClose:    app.beforeClose,
		OnShutdown:       app.shutdown,
		Bind:             []interface{}{app},
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: "tamumux-desktop-" + hex.EncodeToString(sum[:8]),
			OnSecondInstanceLaunch: func(options.SecondInstanceData) {
				app.onSecondInstance(nil)
			},
		},
		EnableDefaultContextMenu: false,
		Windows: &windows.Options{
			Theme:                windows.SystemDefault,
			WebviewIsTransparent: false,
			WindowIsTranslucent:  false,
		},
		Mac: &mac.Options{
			About: &mac.AboutInfo{
				Title:   "TamuMux " + version.Version,
				Message: "One local OpenAI-compatible endpoint for your authorized accounts.\nCommit " + version.Commit,
				Icon:    appIcon,
			},
		},
		Linux: &linux.Options{
			Icon:        appIcon,
			ProgramName: "tamumux",
		},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "tamumux desktop:", err)
		os.Exit(1)
	}
}

func windowTitle(profile string) string {
	if profile == "" || profile == config.DefaultProfile {
		return "TamuMux"
	}
	return "TamuMux — profile " + profile
}
