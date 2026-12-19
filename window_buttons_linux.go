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
// outranks the desktop's, and open windows follow it at once. Run it on the
// GTK thread once GTK has started.
func showWindowButtons() {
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
