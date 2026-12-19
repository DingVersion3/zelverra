package desktop

import (
	"bufio"
	"os/exec"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"
)

// privateBus starts a session bus of the test's own, so the test neither
// depends on nor touches the desktop's. It skips where dbus-daemon is not
// installed.
func privateBus(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("dbus-daemon"); err != nil {
		t.Skip("dbus-daemon is not installed")
	}
	cmd := exec.Command("dbus-daemon", "--session", "--nofork", "--print-address")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("read the bus address: %v", err)
	}
	return strings.TrimSpace(addr)
}

func TestTrayHostMissing(t *testing.T) {
	addr := privateBus(t)
	connect := func(opts ...dbus.ConnOption) (*dbus.Conn, error) { return dbus.Connect(addr, opts...) }
	if why := trayHostMissing(connect); !strings.Contains(why, "no tray host") {
		t.Errorf("bus with no host: %q", why)
	}
	// A tray host takes the watcher name.
	host, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	if r, err := host.RequestName(statusNotifierWatcher, dbus.NameFlagDoNotQueue); err != nil || r != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("own the watcher name: %v %v", r, err)
	}
	if why := trayHostMissing(connect); why != "" {
		t.Errorf("bus with a host: %q", why)
	}
	noBus := func(...dbus.ConnOption) (*dbus.Conn, error) { return dbus.Connect("unix:path=/nonexistent/bus") }
	if why := trayHostMissing(noBus); !strings.Contains(why, "no session bus") {
		t.Errorf("no bus: %q", why)
	}
}
