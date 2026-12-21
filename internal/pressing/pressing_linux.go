//go:build !server

package pressing

/*
#cgo pkg-config: gtk4 webkitgtk-6.0
#include <gtk/gtk.h>
#include <stdbool.h>
#include <webkit/webkit.h>

static void look(GtkWidget *w, const char *label, GtkWidget **button, GString *text) {
	if (GTK_IS_BUTTON(w)) {
		if (!g_strcmp0(gtk_button_get_label(GTK_BUTTON(w)), label)) *button = w;
		return;
	}
	if (GTK_IS_LABEL(w)) g_string_append_printf(text, "%s\n", gtk_label_get_text(GTK_LABEL(w)));
	for (GtkWidget *c = gtk_widget_get_first_child(w); c; c = gtk_widget_get_next_sibling(c)) look(c, label, button, text);
}

// press returns the text of the question, or NULL if there is none with such a button.
static char *press(const char *label, int how) {
	GListModel *windows = gtk_window_get_toplevels();
	for (guint i = 0; i < g_list_model_get_n_items(windows); i++) {
		g_autoptr(GtkWidget) window = g_list_model_get_item(windows, i);
		if (!gtk_widget_has_css_class(window, "message")) continue;
		GtkWidget *button = NULL;
		GString *text = g_string_new("");
		look(window, label, &button, text);
		if (button && how == 1 && !gtk_widget_is_sensitive(button)) button = NULL;
		if (button && how) g_signal_emit_by_name(button, "clicked");
		char *found = g_string_free(text, !button);
		if (button) return found;
	}
	return NULL;
}

static bool pressReturn(void) {
	GListModel *windows = gtk_window_get_toplevels();
	for (guint i = 0; i < g_list_model_get_n_items(windows); i++) {
		g_autoptr(GtkWidget) window = g_list_model_get_item(windows, i);
		if (!gtk_widget_has_css_class(window, "message")) continue;
		gtk_widget_activate_default(window);
		return true;
	}
	return false;
}

// save returns what the dialog says, or NULL if there is none yet, or if it has
// not found the folder. GTK also keeps a dialog that it never shows, when the
// desktop shows its own in place of it. Nobody could answer that one.
static char *save(bool yes) {
	GListModel *windows = gtk_window_get_toplevels();
	for (guint i = 0; i < g_list_model_get_n_items(windows); i++) {
		g_autoptr(GtkWidget) window = g_list_model_get_item(windows, i);
		if (!GTK_IS_FILE_CHOOSER_DIALOG(window) || !gtk_widget_get_mapped(window)) continue;
		g_autoptr(GFile) file = gtk_file_chooser_get_file(GTK_FILE_CHOOSER(window));
		if (!file) return NULL;
		g_autofree char *path = g_file_get_path(file);
		char *found = g_strdup_printf("%s\n%s", gtk_window_get_title(GTK_WINDOW(window)), path);
		gtk_dialog_response(GTK_DIALOG(window), yes ? GTK_RESPONSE_ACCEPT : GTK_RESPONSE_CANCEL);
		return found;
	}
	return NULL;
}

static WebKitWebView *web_view_in(GtkWidget *w) {
	if (WEBKIT_IS_WEB_VIEW(w)) return WEBKIT_WEB_VIEW(w);
	WebKitWebView *found = NULL;
	for (GtkWidget *c = gtk_widget_get_first_child(w); c && !found; c = gtk_widget_get_next_sibling(c)) found = web_view_in(c);
	return found;
}

static WebKitWebView *web_view(void) {
	GListModel *windows = gtk_window_get_toplevels();
	WebKitWebView *found = NULL;
	for (guint i = 0; i < g_list_model_get_n_items(windows) && !found; i++) {
		g_autoptr(GtkWidget) window = g_list_model_get_item(windows, i);
		found = web_view_in(window);
	}
	return found;
}

static bool inspector(void) {
	return webkit_settings_get_enable_developer_extras(webkit_web_view_get_settings(web_view()));
}

static void paste(const char *text) {
	WebKitWebView *view = web_view();
	gdk_clipboard_set_text(gtk_widget_get_clipboard(GTK_WIDGET(view)), text);
	webkit_web_view_execute_editing_command(view, WEBKIT_EDITING_COMMAND_PASTE);
}
*/
import "C"

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// key needs X11 and xdotool. Wayland keeps programs from pressing keys.
func key(name string) error {
	out, err := exec.Command("xdotool", "getactivewindow", "getwindowpid").Output()
	if err != nil {
		return err
	}
	if process := strings.TrimSpace(string(out)); process != fmt.Sprint(os.Getpid()) {
		return fmt.Errorf("the keyboard belongs to process %s", process)
	}
	return exec.Command("xdotool", "key", strings.Replace(name, "mod", "ctrl", 1)).Run()
}

func pressReturn() (found bool) {
	application.InvokeSync(func() { found = bool(C.pressReturn()) })
	return found
}

// offers knows of nothing here. The test asks the clipboards instead.
func offers() string { return "" }

func inspector() (found bool) {
	application.InvokeSync(func() { found = bool(C.inspector()) })
	return found
}

func paste(text string) bool {
	t := C.CString(text)
	defer C.free(unsafe.Pointer(t))
	application.InvokeSync(func() { C.paste(t) })
	return true
}

func press(label string, how int) (string, bool) {
	return take(func() *C.char {
		l := C.CString(label)
		defer C.free(unsafe.Pointer(l))
		return C.press(l, C.int(how))
	})
}

func save(yes bool) (string, bool) {
	return take(func() *C.char { return C.save(C.bool(yes)) })
}

func take(find func() *C.char) (string, bool) {
	var text *C.char
	application.InvokeSync(func() { text = find() })
	if text == nil {
		return "", false
	}
	defer C.g_free(C.gpointer(text))
	return C.GoString(text), true
}

func sawInstead() string { return "" }
