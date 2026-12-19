package desktop

import (
	"fmt"

	"github.com/godbus/dbus/v5"
)

// statusNotifierWatcher is the session bus name a Linux desktop's tray
// host owns. Tray icons (StatusNotifierItems) register with it.
const statusNotifierWatcher = "org.kde.StatusNotifierWatcher"

// TrayHostMissing says why no tray icon can show on this desktop, or ""
// when one can. On Linux the tray is a StatusNotifierItem on the session
// bus, and it shows only where a tray host owns the watcher name: KDE,
// most other desktops, and GNOME with the AppIndicator extension. Wails
// logs nothing in a production build, so main logs this instead.
func TrayHostMissing() string {
	return trayHostMissing(dbus.ConnectSessionBus)
}

func trayHostMissing(connect func(...dbus.ConnOption) (*dbus.Conn, error)) string {
	conn, err := connect()
	if err != nil {
		return fmt.Sprintf("no session bus to show a tray icon on: %v", err)
	}
	defer conn.Close()
	var has bool
	if err := conn.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, statusNotifierWatcher).Store(&has); err != nil {
		return fmt.Sprintf("could not ask the session bus for a tray host: %v", err)
	}
	if !has {
		return "this desktop has no tray host (no " + statusNotifierWatcher + " on the session bus)"
	}
	return ""
}
