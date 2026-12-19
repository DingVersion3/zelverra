package desktop

import (
	"slices"
	"strings"
)

// WindowButtons returns a GTK decoration layout (the gtk-decoration-layout
// setting) that has minimise, maximise and close buttons, keeping the rest
// of layout as the desktop set it.
//
// GNOME's default layout, "appmenu:close", shows only a close button, and
// GTK uses it even outside GNOME (WSLg, for one), so Zelverra's window had
// no way to minimise. The missing buttons go next to close, on its side of
// the title bar: before it on the right ("minimize,maximize,close"), after
// it on the left ("close,minimize,maximize"), as each platform orders them.
//
// The layout is button names separated by commas; a colon separates the
// left side from the right. A layout with no colon has every button on the
// left.
func WindowButtons(layout string) string {
	left, right, hasColon := strings.Cut(layout, ":")
	l, r := names(left), names(right)
	has := func(name string) bool { return slices.Contains(l, name) || slices.Contains(r, name) }
	var missing []string
	for _, n := range []string{"minimize", "maximize"} {
		if !has(n) {
			missing = append(missing, n)
		}
	}
	switch {
	case len(missing) == 0 && has("close"):
		return layout
	case slices.Contains(l, "close"):
		l = slices.Insert(l, slices.Index(l, "close")+1, missing...)
	case slices.Contains(r, "close"):
		r = slices.Insert(r, slices.Index(r, "close"), missing...)
	default:
		// No close button at all: all three go on the right.
		r = append(r, append(missing, "close")...)
		hasColon = true
	}
	if !hasColon && len(r) == 0 {
		return strings.Join(l, ",")
	}
	return strings.Join(l, ",") + ":" + strings.Join(r, ",")
}

// names splits one side of a layout into button names.
func names(side string) []string {
	var out []string
	for _, n := range strings.Split(side, ",") {
		if n = strings.TrimSpace(n); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// MaximizedButtonCSS keeps the maximise button's square the same size while
// the window is maximised. GTK then shows its "restore" icon, which the
// Adwaita theme draws as a smaller square, so the button looked as if it
// shrank. This hides that icon and draws the usual maximise icon in its
// place; it changes nothing else, and only while the window is maximised.
const MaximizedButtonCSS = `window.maximized windowcontrols button.maximize image { opacity: 0; }
window.maximized windowcontrols button.maximize {
  background-image: -gtk-icontheme("window-maximize-symbolic");
  background-repeat: no-repeat;
  background-position: center;
  background-size: 16px 16px;
}
`
