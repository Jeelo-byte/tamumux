//go:build darwin && cgo

package main

/*
#cgo LDFLAGS: -framework Cocoa
#include <stdlib.h>

void tamumuxTrayShowOrUpdate(const char *titleUTF8, const char *linesJoinedUTF8);
void tamumuxTrayHide(void);
*/
import "C"

import (
	"strings"
	"sync"
	"unsafe"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/widgets"
)

var (
	trayAppMu sync.RWMutex
	trayApp   *App
)

type nativeTray struct {
	mu      sync.Mutex
	visible bool
}

func newNativeTray(app *App) *nativeTray {
	trayAppMu.Lock()
	trayApp = app
	trayAppMu.Unlock()
	return &nativeTray{}
}

func (t *nativeTray) Update(st api.ServiceStatus, enabled bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !enabled {
		if t.visible {
			C.tamumuxTrayHide()
			t.visible = false
		}
		return
	}
	sum := widgets.FormatSummary(st)
	cTitle := C.CString(sum.Title)
	cLines := C.CString(strings.Join(sum.Lines, "\n"))
	defer C.free(unsafe.Pointer(cTitle))
	defer C.free(unsafe.Pointer(cLines))
	C.tamumuxTrayShowOrUpdate(cTitle, cLines)
	t.visible = true
}

func (t *nativeTray) Close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.visible {
		C.tamumuxTrayHide()
		t.visible = false
	}
	trayAppMu.Lock()
	trayApp = nil
	trayAppMu.Unlock()
}

//export tamumuxTrayAction
func tamumuxTrayAction(actionID C.int) {
	trayAppMu.RLock()
	app := trayApp
	trayAppMu.RUnlock()
	if app == nil {
		return
	}
	go func() {
		switch int(actionID) {
		case 1:
			app.ShowWindow()
		case 2:
			app.syncWidgets()
			app.emit(EventMenu, MenuRefresh)
		case 3:
			if url, err := app.CopyEndpointURL(); err == nil {
				app.notice("success", "OpenAI URL copied: "+url)
			}
		case 4:
			if url, err := app.CopyAnthropicURL(); err == nil {
				app.notice("success", "Anthropic URL copied: "+url)
			}
		case 5:
			app.QuitWindow()
		}
	}()
}
