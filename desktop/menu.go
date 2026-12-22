package main

import (
	"fmt"
	goruntime "runtime"
	"strings"

	"github.com/wailsapp/wails/v2/pkg/menu"
	"github.com/wailsapp/wails/v2/pkg/menu/keys"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/jeelo-byte/tamumux/internal/version"
)

// Menu actions are forwarded to the frontend via EventMenu so a single code path
// (the React UI) handles navigation, confirmations and toasts.
const (
	MenuNavOverview     = "nav:overview"
	MenuNavAccounts     = "nav:accounts"
	MenuNavRouting      = "nav:routing"
	MenuNavUsage        = "nav:usage"
	MenuNavConnections  = "nav:connections"
	MenuNavActivity     = "nav:activity"
	MenuRefresh         = "refresh"
	MenuToggleTheme     = "toggle-theme"
	MenuShortcuts       = "shortcuts"
	MenuCopyLocalKey    = "copy-local-key"
	MenuExportCSV       = "export:csv"
	MenuExportJSON      = "export:json"
	MenuRunDoctor       = "run-doctor"
	MenuCheckUpdates    = "check-updates"
	MenuStartService    = "start-service"
	MenuStopService     = "stop-service"
	MenuStopServiceQuit = "stop-service-quit"
)

func (a *App) menuAction(action string) func(*menu.CallbackData) {
	return func(*menu.CallbackData) { a.emit(EventMenu, action) }
}

func (a *App) buildMenu() *menu.Menu {
	root := menu.NewMenu()
	if goruntime.GOOS == "darwin" {
		root.Append(menu.AppMenu())
	}

	file := root.AddSubmenu("File")
	file.AddText("Export Usage as CSV…", keys.CmdOrCtrl("e"), a.menuAction(MenuExportCSV))
	file.AddText("Export Usage as JSON…", keys.Combo("e", keys.CmdOrCtrlKey, keys.ShiftKey), a.menuAction(MenuExportJSON))
	file.AddSeparator()
	file.AddText("Quit Window (keep service running)", keys.CmdOrCtrl("w"), func(*menu.CallbackData) { a.QuitWindow() })
	file.AddText(label("Stop Service & Quit"), keys.Combo("q", keys.CmdOrCtrlKey, keys.ShiftKey), a.menuAction(MenuStopServiceQuit))

	if goruntime.GOOS == "darwin" {
		root.Append(menu.EditMenu())
	}

	svc := root.AddSubmenu("Service")
	svc.AddText("Start Service", keys.Combo("s", keys.CmdOrCtrlKey, keys.ShiftKey), a.menuAction(MenuStartService))
	svc.AddText("Stop Service…", keys.Combo("x", keys.CmdOrCtrlKey, keys.ShiftKey), a.menuAction(MenuStopService))
	svc.AddSeparator()
	svc.AddText("Copy Endpoint URL", keys.Combo("c", keys.CmdOrCtrlKey, keys.ShiftKey), func(*menu.CallbackData) {
		url, err := a.CopyEndpointURL()
		if err != nil {
			a.notice("error", "Copy endpoint URL failed: "+err.Error())
			return
		}
		a.notice("success", "Endpoint URL copied: "+url)
	})
	svc.AddText("Copy Local Key…", keys.Combo("k", keys.CmdOrCtrlKey, keys.ShiftKey), a.menuAction(MenuCopyLocalKey))
	svc.AddSeparator()
	svc.AddText("Run Doctor", keys.Combo("d", keys.CmdOrCtrlKey, keys.ShiftKey), a.menuAction(MenuRunDoctor))
	svc.AddText("Check for Updates", nil, a.menuAction(MenuCheckUpdates))

	view := root.AddSubmenu("View")
	view.AddText("Overview", keys.CmdOrCtrl("1"), a.menuAction(MenuNavOverview))
	view.AddText(label("Accounts & Keys"), keys.CmdOrCtrl("2"), a.menuAction(MenuNavAccounts))
	view.AddText(label("Routing & Limits"), keys.CmdOrCtrl("3"), a.menuAction(MenuNavRouting))
	view.AddText("Usage", keys.CmdOrCtrl("4"), a.menuAction(MenuNavUsage))
	view.AddText("Connections", keys.CmdOrCtrl("5"), a.menuAction(MenuNavConnections))
	view.AddText(label("Activity & Settings"), keys.CmdOrCtrl("6"), a.menuAction(MenuNavActivity))
	view.AddSeparator()
	view.AddText("Refresh", keys.CmdOrCtrl("r"), a.menuAction(MenuRefresh))
	view.AddText("Toggle Dark/Light Theme", keys.Combo("l", keys.CmdOrCtrlKey, keys.ShiftKey), a.menuAction(MenuToggleTheme))
	view.AddSeparator()
	view.AddText("Show Window", nil, func(*menu.CallbackData) { a.ShowWindow() })
	view.AddText("Hide Window", keys.CmdOrCtrl("m"), func(*menu.CallbackData) { a.HideWindow() })

	help := root.AddSubmenu("Help")
	help.AddText("Keyboard Shortcuts", keys.Key("F1"), a.menuAction(MenuShortcuts))
	help.AddText("TAMU AI Usage Allowance Docs", nil, func(*menu.CallbackData) {
		_ = a.OpenExternalURL("https://docs.tamus.ai/docs/prod/daily-usage-allowance/")
	})
	help.AddSeparator()
	help.AddText("About TamuMux", nil, func(*menu.CallbackData) {
		if a.ctx == nil {
			return
		}
		info := version.Get()
		_, _ = wailsruntime.MessageDialog(a.ctx, wailsruntime.MessageDialogOptions{
			Type:  wailsruntime.InfoDialog,
			Title: "About TamuMux",
			Message: fmt.Sprintf("TamuMux %s (%s)\nCommit %s · built %s\n%s/%s · %s\nProfile: %s\n\nClosing this window keeps the tamumuxd service running in the background.",
				info.Version, info.Channel, info.Commit, info.BuildDate, info.OS, info.Arch, info.GoVersion, a.paths.Profile),
		})
	})
	return root
}

// label escapes '&' for Windows menus, where a single '&' marks a mnemonic.
func label(s string) string {
	if goruntime.GOOS == "windows" {
		return strings.ReplaceAll(s, "&", "&&")
	}
	return s
}
