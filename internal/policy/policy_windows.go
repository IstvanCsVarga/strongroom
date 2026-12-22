package policy

import (
	"errors"
	"math"

	"golang.org/x/sys/windows/registry"
)

// Read returns the rules that the values of this key are. Only an administrator
// can write below HKEY_LOCAL_MACHINE\SOFTWARE\Policies, by hand or with a group
// policy for the computer. The same key under HKEY_CURRENT_USER, where a
// policy for a user goes, is never read.
func Read() Rules { return fromKey(registry.LOCAL_MACHINE, `SOFTWARE\Policies\Strongroom`) }

// fromKey takes the key to read, for tests.
func fromKey(root registry.Key, path string) Rules {
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return Rules{}
	}
	if err != nil {
		return unreadable()
	}
	defer k.Close()
	values := map[string]any{}
	for _, name := range names {
		text, _, err := k.GetStringValue(name)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err == nil {
			values[name] = text
		} else if n, _, err := k.GetIntegerValue(name); err == nil && n <= math.MaxInt64 {
			values[name] = int64(n)
		} else {
			values[name] = nil // of a kind that says nothing, or not to be read
		}
	}
	return understand(values)
}
