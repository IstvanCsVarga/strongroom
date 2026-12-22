// Package policy reads the rules that an organization has set for Strongroom on
// this computer. A rule only takes something away, so one that is there and
// that Strongroom does not understand counts as the strictest that it could be.
package policy

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Rules are what the organization has set. The zero value sets nothing.
type Rules struct {
	// App says that the browser sign-in has to use the organization's app, which
	// AppID and AppTenant name. They are empty if the rules name one that cannot
	// be used: then nobody signs in with the browser.
	App              bool
	AppID, AppTenant string
	// Updates is the most that Strongroom may do about newer versions: Off,
	// Tell, or nothing if the rules do not say.
	Updates string
	// ClipboardSeconds is the longest that a copied secret may stay, or 0 if the
	// rules do not say.
	ClipboardSeconds int
	// NoFiles says that no secret and no private key may go into a file.
	NoFiles bool
	// Unclear tells the user about rules that are there and that do not count
	// as they are written, in a sentence or more. It quotes no value.
	Unclear string
}

const (
	Off  = "off"  // never look for newer versions
	Tell = "tell" // tell about one, and never install it
)

// Shortest is the shortest time that the settings offer for a copied secret.
const Shortest = 10

// The names of the rules, which are the same on every system.
const (
	appID     = "AppID"
	appTenant = "AppTenant"
	updates   = "Updates"
	clipboard = "ClipboardSeconds"
	files     = "FilesWithSecrets"
)

var names = []string{appID, appTenant, updates, clipboard, files}

// Microsoft gives every app and every tenant a GUID.
var guid = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// understand turns what a source has under the names of the rules into rules.
// A value is a string, a bool, an int64 or a float64. One of another kind is
// anything else, such as nil. What is under other names is ignored.
func understand(values map[string]any) Rules {
	var r Rules
	var unclear []string

	id, named := values[appID]
	in, placed := values[appTenant]
	if named || placed {
		// The two count together, or not at all.
		r.App = true
		id, in := identifier(id), identifier(in)
		if id == "" && named {
			unclear = append(unclear, appID)
		}
		if in == "" && placed {
			unclear = append(unclear, appTenant)
		}
		if id != "" && in != "" {
			r.AppID, r.AppTenant = id, in
		}
		// One that is not there was not set in a way that nobody understands.
		if there, missing := appID, appTenant; named != placed {
			if placed {
				there, missing = appTenant, appID
			}
			r.Unclear = "Your organization has set " + there + " without " + missing + ", and the two only count together, so nobody can sign in with the browser."
		}
	}
	if v, ok := values[updates]; ok {
		if r.Updates, _ = v.(string); r.Updates != Off && r.Updates != Tell {
			r.Updates = Off
			unclear = append(unclear, updates)
		}
	}
	if v, ok := values[clipboard]; ok {
		// More seconds than these would not fit into the time of a timer.
		if n, ok := whole(v); ok && n > 0 && n <= math.MaxInt32 {
			r.ClipboardSeconds = int(n)
		} else {
			r.ClipboardSeconds = Shortest
			unclear = append(unclear, clipboard)
		}
	}
	if v, ok := values[files]; ok {
		allowed, ok := v.(bool)
		if n, isNumber := whole(v); isNumber && (n == 0 || n == 1) {
			allowed, ok = n == 1, true
		}
		r.NoFiles = !ok || !allowed
		if !ok {
			unclear = append(unclear, files)
		}
	}

	if len(unclear) > 0 {
		r.Unclear = also(r.Unclear, "Your organization has set "+list(unclear)+" in a way that Strongroom does not understand, so the strictest counts there.")
	}
	return r
}

// unreadable is for rules that are there and that cannot be read at all: each
// of them counts as there and not understood.
func unreadable() Rules {
	values := map[string]any{}
	for _, name := range names {
		values[name] = nil
	}
	r := understand(values)
	r.Unclear = "Strongroom could not read the rules that your organization has set on this computer, so the strictest counts for all of them."
	return r
}

// fromJSON reads rules that are written as one JSON object. A name counts in
// any capitals, as in the registry of Windows. Whoever has written one that
// Strongroom does not know may believe that a rule is in force, so the user
// is told each of them. A name that is there twice counts as one that was not
// understood: nobody knows which of the two was meant.
func fromJSON(b []byte) Rules {
	file := json.NewDecoder(bytes.NewReader(b))
	if start, err := file.Token(); err != nil || start != json.Delim('{') {
		return unreadable()
	}
	values := map[string]any{}
	var unknown []string
	for file.More() {
		token, err := file.Token()
		name, _ := token.(string)
		var value any
		if err == nil {
			err = file.Decode(&value)
		}
		if err != nil {
			return unreadable()
		}
		i := slices.IndexFunc(names, func(known string) bool { return strings.EqualFold(known, name) })
		if i < 0 {
			// As Go writes a string, so that it is one line and shows where it ends.
			if written := strconv.Quote(name); !slices.Contains(unknown, written) {
				unknown = append(unknown, written)
			}
			continue
		}
		if _, twice := values[names[i]]; twice {
			value = nil
		}
		values[names[i]] = value
	}
	// The object ends, and nothing comes after it.
	if _, err := file.Token(); err != nil {
		return unreadable()
	}
	if _, err := file.Token(); err != io.EOF {
		return unreadable()
	}
	r := understand(values)
	switch len(unknown) {
	case 0:
	case 1:
		r.Unclear = also(r.Unclear, "Strongroom does not know the name "+unknown[0]+" in your organization's rules, so it changes nothing.")
	default:
		r.Unclear = also(r.Unclear, "Strongroom does not know the names "+list(unknown)+" in your organization's rules, so they change nothing.")
	}
	return r
}

// also puts a sentence after what is said already.
func also(said, sentence string) string {
	if said == "" {
		return sentence
	}
	return said + " " + sentence
}

// identifier returns a GUID in small letters, or nothing if v is none.
func identifier(v any) string {
	text, _ := v.(string)
	if text = strings.ToLower(text); guid.MatchString(text) {
		return text
	}
	return ""
}

// whole tells whether v is a number without a fraction, as an int64 is and as
// a float64 can be: JSON has only one kind of number.
func whole(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case float64:
		// Beyond these, a float64 has no room for every whole number.
		if n == math.Trunc(n) && math.Abs(n) < 1<<53 {
			return int64(n), true
		}
	}
	return 0, false
}

// list names things in a sentence: "a", "a and b", "a, b and c".
func list(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}
