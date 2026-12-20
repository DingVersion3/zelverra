package main

import (
	"context"
	_ "embed"
	"log"
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/DingVersion3/zelverra/internal/desktop"
	"github.com/DingVersion3/zelverra/internal/services"
)

// The tray icon is the app icon (build/appicon.png) at 64 pixels. Make it
// again from build/appicon.png when the app icon changes.
//
//go:embed build/trayicon.png
var trayIcon []byte

func init() {
	application.RegisterEvent[services.CheckingPausedEvent](services.EventCheckingPaused)
}

// startTray puts Zelverra in the system tray while it runs, with the menu
// docs/frontend-spec.md describes: Open Zelverra, Check now, Pause or
// Resume checking, and Quit. Clicking the icon opens the window where the
// platform reports clicks (Windows, most Linux trays); the menu is
// on a right-click. Closing the window still quits: the tray never keeps
// Zelverra running on its own.
//
// Where there is no tray (a Linux desktop with no StatusNotifierItem host,
// or no session bus), one line is logged and the app runs as before,
// without an icon. The icon still waits on the bus: a tray host that
// starts later shows it.
//
// The menu's actions run with ctx, which ends when the app quits.
func startTray(ctx context.Context, app *application.App, window *application.WebviewWindow, checking desktop.Checking) {
	open := func() {
		window.Show()
		window.UnMinimise()
		window.Focus()
	}

	var items *desktop.TrayMenu
	menu := application.NewMenu()
	menu.Add(desktop.TrayOpen).OnClick(func(*application.Context) { open() })
	menu.Add(desktop.TrayCheckNow).OnClick(func(*application.Context) {
		desktop.Do(func() error { return items.CheckNow(ctx) })
	})
	pause := menu.Add(desktop.TrayPause)
	items = desktop.NewTrayMenu(checking, func(label string) { pause.SetLabel(label) })
	pause.OnClick(func(*application.Context) {
		desktop.Do(func() error { return items.TogglePause(ctx) })
	})
	menu.AddSeparator()
	menu.Add(desktop.TrayQuit).OnClick(func(*application.Context) { app.Quit() })

	// The label a screen or "Remove all my data" leaves follows here.
	app.Event.On(services.EventCheckingPaused, func(e *application.CustomEvent) {
		if d, ok := e.Data.(services.CheckingPausedEvent); ok {
			items.PausedChanged(d.Paused)
		}
	})
	if err := items.Refresh(ctx); err != nil {
		log.Printf("tray: %v", err)
	}

	tray := app.SystemTray.New()
	if runtime.GOOS == "linux" {
		// The item's name for the tray host, which would say "Wails".
		tray.SetLabel("Zelverra")
	}
	tray.SetIcon(trayIcon)
	tray.SetTooltip("Zelverra")
	tray.SetMenu(menu).OnClick(open)

	go func() {
		if why := desktop.TrayHostMissing(); why != "" {
			log.Printf("no tray icon: %s; Zelverra runs without one", why)
		}
	}()
}
