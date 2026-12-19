//go:build linux && cgo && !gtk3 && !purego

package main

/*
#cgo pkg-config: gtk4
#include <stdlib.h>
#include <gtk/gtk.h>

static char *zelverra_decoration_layout(void) {
	GtkSettings *s = gtk_settings_get_default();
	char *layout = NULL;
	if (s != NULL) {
		g_object_get(s, "gtk-decoration-layout", &layout, NULL);
	}
	return layout;
}

static void zelverra_add_css(const char *css) {
	GdkDisplay *d = gdk_display_get_default();
	if (d == NULL) {
		return;
	}
	GtkCssProvider *p = gtk_css_provider_new();
#if GTK_CHECK_VERSION(4, 12, 0)
	gtk_css_provider_load_from_string(p, css);
#else
	gtk_css_provider_load_from_data(p, css, -1);
#endif
	gtk_style_context_add_provider_for_display(d, GTK_STYLE_PROVIDER(p), GTK_STYLE_PROVIDER_PRIORITY_APPLICATION);
	g_object_unref(p);
}

static void zelverra_set_decoration_layout(const char *layout) {
	GtkSettings *s = gtk_settings_get_default();
	if (s != NULL) {
		g_object_set(s, "gtk-decoration-layout", layout, NULL);
	}
}
*/
import "C"

import (
	"unsafe"

	"github.com/DingVersion3/zelverra/internal/desktop"
)

// showWindowButtons gives the window's title bar minimise and maximise
// buttons next to close. GTK draws the title bar itself and lays its
// buttons out by the desktop's gtk-decoration-layout, which is
// "appmenu:close" (close only) on GNOME and under WSLg. A value the app sets
// outranks the desktop's, and open windows follow it at once. It also adds
// desktop.MaximizedButtonCSS, so the maximise button keeps its size while
// the window is maximised. Run it on the GTK thread once GTK has started.
func showWindowButtons() {
	css := C.CString(desktop.MaximizedButtonCSS)
	C.zelverra_add_css(css)
	C.free(unsafe.Pointer(css))

	var layout string
	if cur := C.zelverra_decoration_layout(); cur != nil {
		layout = C.GoString(cur)
		C.g_free(C.gpointer(cur))
	}
	want := desktop.WindowButtons(layout)
	if want == layout {
		return
	}
	cs := C.CString(want)
	defer C.free(unsafe.Pointer(cs))
	C.zelverra_set_decoration_layout(cs)
}
