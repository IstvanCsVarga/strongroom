//go:build !server

package pressing

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework AppKit -framework WebKit
#import <AppKit/AppKit.h>
#import <WebKit/WebKit.h>
#include <stdlib.h>
#include <string.h>

// press returns the text of the question, or NULL if there is none with such a button.
static char *press(const char *label, int how) {
	__block char *found = NULL;
	dispatch_sync(dispatch_get_main_queue(), ^{
		for (NSWindow *window in NSApp.windows) {
			NSWindow *sheet = window.attachedSheet;
			if (!sheet || [sheet isKindOfClass:NSSavePanel.class]) continue;
			NSMutableArray<NSView *> *views = [NSMutableArray arrayWithObject:sheet.contentView];
			NSMutableString *text = [NSMutableString string];
			NSButton *button = nil;
			for (NSUInteger i = 0; i < views.count; i++) {
				NSView *v = views[i];
				if ([v isKindOfClass:NSButton.class] && [((NSButton *)v).title isEqualToString:@(label)]) button = (NSButton *)v;
				if ([v isKindOfClass:NSTextField.class]) [text appendFormat:@"%@\n", ((NSTextField *)v).stringValue];
				[views addObjectsFromArray:v.subviews];
			}
			if (!button || (how == 1 && !button.enabled)) continue;
			found = strdup(text.UTF8String);
			if (how == 1) [button performClick:nil];
			if (how == 2) [button sendAction:button.action to:button.target];
			return;
		}
	});
	return found;
}

static bool pressReturn(void) {
	__block bool found = false;
	dispatch_sync(dispatch_get_main_queue(), ^{
		for (NSWindow *window in NSApp.windows) {
			NSWindow *sheet = window.attachedSheet;
			if (!sheet || [sheet isKindOfClass:NSSavePanel.class]) continue;
			found = true;
			[sheet performKeyEquivalent:[NSEvent keyEventWithType:NSEventTypeKeyDown location:NSZeroPoint modifierFlags:0 timestamp:NSProcessInfo.processInfo.systemUptime
				windowNumber:sheet.windowNumber context:nil characters:@"\r" charactersIgnoringModifiers:@"\r" isARepeat:NO keyCode:36]];
			return;
		}
	});
	return found;
}

// save returns what the dialog says, or NULL if there is none.
static char *save(bool yes) {
	__block char *found = NULL;
	dispatch_sync(dispatch_get_main_queue(), ^{
		for (NSWindow *window in NSApp.windows) {
			NSSavePanel *panel = (NSSavePanel *)window.attachedSheet;
			if (![panel isKindOfClass:NSSavePanel.class]) continue;
			found = strdup([NSString stringWithFormat:@"%@\n%@", panel.message, panel.URL.path].UTF8String);
			[window endSheet:panel returnCode:yes ? NSModalResponseOK : NSModalResponseCancel];
			return;
		}
	});
	return found;
}

static WKWebView *webView(NSView *in) {
	if ([in isKindOfClass:WKWebView.class]) return (WKWebView *)in;
	for (NSView *v in in.subviews) {
		WKWebView *found = webView(v);
		if (found) return found;
	}
	return nil;
}

static void key(const char *text, int code, bool command) {
	dispatch_sync(dispatch_get_main_queue(), ^{
		for (NSWindow *window in NSApp.windows) {
			if (!webView(window.contentView)) continue;
			for (NSNumber *type in @[@(NSEventTypeKeyDown), @(NSEventTypeKeyUp)])
				[NSApp postEvent:[NSEvent keyEventWithType:type.unsignedLongValue location:NSZeroPoint modifierFlags:command ? NSEventModifierFlagCommand : 0
					timestamp:NSProcessInfo.processInfo.systemUptime windowNumber:window.windowNumber context:nil
					characters:@(text) charactersIgnoringModifiers:@(text) isARepeat:NO keyCode:code] atStart:NO];
		}
	});
}

// paste has the window read from a pasteboard of its own, as it does for the
// Services menu. From there on it is the same as any paste.
static bool paste(const char *text) {
	__block bool done = false;
	dispatch_sync(dispatch_get_main_queue(), ^{
		NSPasteboard *own = [NSPasteboard pasteboardWithUniqueName];
		[own setString:@(text) forType:NSPasteboardTypeString];
		for (NSWindow *window in NSApp.windows) // which only knows this name for plain text
			done = done || [[webView(window.contentView) validRequestorForSendType:nil returnType:@"NSStringPboardType"] readSelectionFromPasteboard:own];
		dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 5 * NSEC_PER_SEC), dispatch_get_main_queue(), ^{ [own releaseGlobally]; });
	});
	return done;
}

// offers asks for the selected text as the Services menu does, but for a
// pasteboard of its own. Then it lists what Writing Tools would do.
static char *offers(void) {
	__block NSMutableString *found = [NSMutableString string];
	dispatch_sync(dispatch_get_main_queue(), ^{
		WKWebView *view = nil;
		for (NSWindow *window in NSApp.windows) view = view ?: webView(window.contentView);
		NSPasteboard *own = [NSPasteboard pasteboardWithUniqueName];
		for (NSString *type in @[NSPasteboardTypeString, NSPasteboardTypeHTML, NSPasteboardTypeRTF, @"NSStringPboardType", @"com.apple.webarchive"]) {
			[[view validRequestorForSendType:type returnType:nil] writeSelectionToPasteboard:own types:@[type]];
			if ([own dataForType:type].length) [found appendFormat:@"a service gets %@ as %@. ", [own stringForType:type], type];
		}
		[own releaseGlobally];
		if (@available(macOS 15, *))
			if ([[view.configuration valueForKey:@"writingToolsBehavior"] integerValue] != NSWritingToolsBehaviorNone) [found appendString:@"Writing Tools work in fields. "];
		for (NSMenuItem *menu in NSApp.mainMenu.itemArray)
			for (NSMenuItem *item in menu.submenu.itemArray) {
				if (![item.title isEqualToString:@"Writing Tools"]) continue;
				[item.submenu update];
				for (NSMenuItem *tool in item.submenu.itemArray)
					if (tool.enabled && !tool.hidden && !tool.separatorItem) [found appendFormat:@"%@: %@. ", item.title, tool.title];
			}
	});
	return strdup(found.UTF8String);
}

static bool inspector(void) {
	__block bool found = false;
	dispatch_sync(dispatch_get_main_queue(), ^{
		for (NSWindow *window in NSApp.windows) {
			WKWebView *view = webView(window.contentView);
			if ([[view.configuration.preferences valueForKey:@"developerExtrasEnabled"] boolValue]) found = true;
			if (@available(macOS 13.3, *))
				if (view.inspectable) found = true;
		}
	});
	return found;
}
*/
import "C"

import (
	"fmt"
	"strings"
	"unsafe"
)

func key(name string) error {
	plain, command := strings.CutPrefix(name, "mod+")
	k, ok := map[string]struct {
		text string
		code C.int
	}{"a": {"a", 0}, "b": {"b", 11}, "w": {"w", 13}, "BackSpace": {"\x7f", 51}, "Tab": {"\t", 48}}[plain]
	if !ok {
		return fmt.Errorf("there is no key %q", name)
	}
	text := C.CString(k.text)
	defer C.free(unsafe.Pointer(text))
	C.key(text, k.code, C.bool(command))
	return nil
}

func paste(text string) bool {
	t := C.CString(text)
	defer C.free(unsafe.Pointer(t))
	return bool(C.paste(t))
}

func press(label string, how int) (string, bool) {
	l := C.CString(label)
	defer C.free(unsafe.Pointer(l))
	return take(C.press(l, C.int(how)))
}

func pressReturn() bool { return bool(C.pressReturn()) }

func offers() string {
	text, _ := take(C.offers())
	return text
}

func inspector() bool { return bool(C.inspector()) }

func save(yes bool) (string, bool) { return take(C.save(C.bool(yes))) }

func take(text *C.char) (string, bool) {
	if text == nil {
		return "", false
	}
	defer C.free(unsafe.Pointer(text))
	return C.GoString(text), true
}

func sawInstead() string { return "" }
