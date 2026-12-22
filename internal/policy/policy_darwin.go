package policy

/*
#cgo LDFLAGS: -framework CoreFoundation
#include <CoreFoundation/CoreFoundation.h>
#include <stdlib.h>

enum { ruleNone, ruleText, ruleWhole, ruleFraction, ruleYes, ruleNo, ruleOther };

// preference says what the preferences of app have for name, and whether a
// configuration profile has forced that. It gives up text for the caller to
// free.
static int preference(const char *app, const char *name, Boolean *forced, char **text, long long *whole, double *fraction) {
	int kind = ruleNone;
	CFStringRef id = CFStringCreateWithCString(NULL, app, kCFStringEncodingUTF8);
	CFStringRef key = CFStringCreateWithCString(NULL, name, kCFStringEncodingUTF8);
	CFPropertyListRef value = id != NULL && key != NULL ? CFPreferencesCopyAppValue(key, id) : NULL;
	if (value != NULL) {
		*forced = CFPreferencesAppValueIsForced(key, id);
		CFTypeID type = CFGetTypeID(value);
		kind = ruleOther;
		if (type == CFStringGetTypeID()) {
			CFIndex size = CFStringGetMaximumSizeForEncoding(CFStringGetLength(value), kCFStringEncodingUTF8) + 1;
			*text = malloc(size);
			if (CFStringGetCString(value, *text, size, kCFStringEncodingUTF8)) kind = ruleText;
		} else if (type == CFBooleanGetTypeID()) {
			kind = CFBooleanGetValue(value) ? ruleYes : ruleNo;
		} else if (type == CFNumberGetTypeID()) {
			if (!CFNumberIsFloatType(value)) {
				if (CFNumberGetValue(value, kCFNumberLongLongType, whole)) kind = ruleWhole;
			} else if (CFNumberGetValue(value, kCFNumberDoubleType, fraction)) {
				kind = ruleFraction;
			}
		}
		CFRelease(value);
	}
	if (key != NULL) CFRelease(key);
	if (id != NULL) CFRelease(id);
	return kind;
}
*/
import "C"

import "unsafe"

// bundle is the app's ID, as in build/darwin/Info.plist. A profile sets
// preferences by it.
const bundle = "io.github.istvancsvarga.strongroom"

// Read returns the rules that a configuration profile has set as preferences
// of the app. What the user has set there, with "defaults write" or by hand,
// is no rule: macOS knows which values a profile forces, and no others count.
func Read() Rules { return fromPreferences(bundle) }

// fromPreferences takes the app whose preferences to read, for tests.
func fromPreferences(app string) Rules {
	values := map[string]any{}
	for _, name := range names {
		if value, there, forced := preference(app, name); there && forced {
			values[name] = value
		}
	}
	return understand(values)
}

// preference returns a text as a string, a switch as a bool and a number as an
// int64 or a float64. A value of another kind is there, and nil.
func preference(app, name string) (value any, there, forced bool) {
	id, key := C.CString(app), C.CString(name)
	defer C.free(unsafe.Pointer(id))
	defer C.free(unsafe.Pointer(key))
	var byProfile C.Boolean
	var text *C.char
	var whole C.longlong
	var fraction C.double
	kind := C.preference(id, key, &byProfile, &text, &whole, &fraction)
	defer C.free(unsafe.Pointer(text))
	switch kind {
	case C.ruleNone:
		return nil, false, false
	case C.ruleText:
		value = C.GoString(text)
	case C.ruleWhole:
		value = int64(whole)
	case C.ruleFraction:
		value = float64(fraction)
	case C.ruleYes:
		value = true
	case C.ruleNo:
		value = false
	}
	return value, true, byProfile != 0
}
