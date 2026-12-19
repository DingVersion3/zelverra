package desktop

import (
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWindowButtons(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"appmenu:close", "appmenu:minimize,maximize,close"}, // GNOME's default
		{":close", ":minimize,maximize,close"},
		{"icon:minimize,maximize,close", "icon:minimize,maximize,close"},
		{"menu:minimize,close", "menu:minimize,maximize,close"},
		{"close:", "close,minimize,maximize:"}, // close on the left stays there
		{"close,minimize,maximize:", "close,minimize,maximize:"},
		{"close", "close,minimize,maximize"}, // no colon: all on the left
		{"", ":minimize,maximize,close"},
		{"menu:", "menu:minimize,maximize,close"},
		{"icon: close ,spacer", "icon:minimize,maximize,close,spacer"},
	} {
		if got := WindowButtons(c.in); got != c.want {
			t.Errorf("WindowButtons(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestStopReturnsAtDeadline: a part whose work never ends, like a request
// that never returns, does not keep the app from quitting.
func TestStopReturnsAtDeadline(t *testing.T) {
	never := make(chan struct{})
	defer close(never)
	var quick atomic.Bool
	start := time.Now()
	left := Stop(200*time.Millisecond,
		Step{Name: "hung request", Stop: func() { <-never }},
		Step{Name: "quick", Stop: func() { quick.Store(true) }},
		Step{Name: "nothing to stop"},
	)
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("Stop took %v with a 200ms deadline", d)
	}
	if !slices.Equal(left, []string{"hung request"}) {
		t.Errorf("left running = %v, want [hung request]", left)
	}
	if !quick.Load() {
		t.Error("a step that stops at once did not run")
	}
}

func TestStopWaitsForEveryStep(t *testing.T) {
	var n atomic.Int32
	slow := func() { time.Sleep(20 * time.Millisecond); n.Add(1) }
	if left := Stop(5*time.Second, Step{Name: "a", Stop: slow}, Step{Name: "b", Stop: slow}); left != nil {
		t.Errorf("left running = %v", left)
	}
	if n.Load() != 2 {
		t.Errorf("Stop returned before its steps ended: %d of 2", n.Load())
	}
	if left := Stop(time.Second); left != nil {
		t.Errorf("no steps: left running = %v", left)
	}
}

func TestWatchdogEndsTheProcess(t *testing.T) {
	code := make(chan int, 1)
	Watchdog(10*time.Millisecond, func(c int) { code <- c })
	select {
	case c := <-code:
		if c == 0 {
			t.Error("a forced exit reported success")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the watchdog never fired")
	}
}

// TestMaximizedButtonCSS: the rule only touches the maximise button of a
// maximised window, and draws the plain maximise icon there.
func TestMaximizedButtonCSS(t *testing.T) {
	for _, rule := range strings.Split(strings.TrimSpace(MaximizedButtonCSS), "}") {
		sel, _, _ := strings.Cut(strings.TrimSpace(rule), "{")
		if sel = strings.TrimSpace(sel); sel == "" {
			continue
		}
		if !strings.HasPrefix(sel, "window.maximized windowcontrols button.maximize") {
			t.Errorf("rule %q reaches beyond a maximised window's maximise button", sel)
		}
	}
	if !strings.Contains(MaximizedButtonCSS, `-gtk-icontheme("window-maximize-symbolic")`) {
		t.Error("the maximised button should draw the usual maximise icon")
	}
}
