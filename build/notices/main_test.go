package main

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestGoParts(t *testing.T) {
	for goos, special := range map[string]string{
		"darwin":  "github.com/keybase/go-keychain",
		"linux":   "github.com/godbus/dbus/v5",
		"windows": "github.com/go-ole/go-ole",
	} {
		parts, err := goParts(goos)
		if err != nil {
			t.Fatal(goos, err)
		}
		for name, words := range map[string]string{
			"Go":                                 "The Go Authors",
			"software.sslmate.com/src/go-pkcs12": "in binary form must reproduce",
			"github.com/wailsapp/wails/v3":       "Permission is hereby granted",
			special:                              "",
		} {
			if text, ok := find(parts, name); !ok || !strings.Contains(text, words) {
				t.Errorf("%s: %s: found %v, text %.60q", goos, name, ok, text)
			}
		}
		// They only stand in the code itself, or not even there.
		hidden := []string{"Copyright (c) 2015 Erik Dubbelboer", "Lucent Technologies"}
		if goos == "windows" {
			hidden = append(hidden, "The w32 Authors", "Ato Araki", "winc Authors", "Yasuhiro Matsumoto")
		}
		for _, who := range hidden {
			if !slices.ContainsFunc(parts, func(p part) bool {
				return strings.Contains(p.text, who) && strings.Contains(p.text, "ermission")
			}) {
				t.Errorf("%s: no licence of %s", goos, who)
			}
		}
		for _, own := range []string{app, "github.com/pkg/browser"} {
			if _, ok := find(parts, own); ok {
				t.Error(goos, "lists the app's own", own)
			}
		}
	}
}

// Go fetches what the other systems need when it is asked for them. If it
// cannot, the error has to say so.
func TestGoPartsSaysWhatGoSaid(t *testing.T) {
	t.Setenv("GOMODCACHE", t.TempDir())
	t.Setenv("GOPROXY", "off")
	_, err := goParts(runtime.GOOS)
	if err == nil || !strings.Contains(err.Error(), "module lookup disabled by GOPROXY=off") {
		t.Errorf("with nothing to fetch from: %v", err)
	}
}

func find(parts []part, name string) (string, bool) {
	for _, p := range parts {
		if p.name == name || strings.HasPrefix(p.name, name+" ") {
			return p.text, true
		}
	}
	return "", false
}

func TestLicences(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "LICENSE.md", "outer")
	write(t, dir, "license_test.go", "no licence")
	write(t, dir, "NOTICE", "a notice")
	write(t, dir, "third/party/COPYING", "inner")
	write(t, dir, "other/LICENSE", "of something that is not used")
	text, err := licences(filepath.Join(dir, "third", "party"), dir)
	if err != nil || text != "inner\n\nouter\n\na notice" {
		t.Errorf("got %q, %v", text, err)
	}
	if _, err := licences(t.TempDir(), ""); err == nil {
		t.Error("nothing found, but no error")
	}
}

func TestUnnamed(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.go", `// Copyright 2009 The Go Authors. All rights reserved.
// See LICENSE.

package a

/*
 * Copyright (C) 2010-2012 Somebody Else. All rights reserved.
 * Do what you want.
 */
var a = "Copyright 2020 no comment"

	// This keeps the copyright notice of 2009.
`)
	write(t, dir, "b.js", "a()\n// Copyright © 2017 Ana <ana@example.com>\n//\n// Be nice.\nb() /** by COPYRIGHT HOLDERS */\n")
	got, err := unnamed("Copyright (c) 2009 The Go Authors. All rights reserved.", []string{filepath.Join(dir, "a.go"), filepath.Join(dir, "b.js")})
	want := []string{"Copyright (C) 2010-2012 Somebody Else. All rights reserved.\nDo what you want.", "Copyright © 2017 Ana <ana@example.com>\n\nBe nice."}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("got %q, %v, want %q", got, err, want)
	}
}

func TestNPMParts(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "package-lock.json", `{"packages": {
		"": {"name": "strongroom-frontend"},
		"node_modules/react": {"version": "1.2.3"},
		"node_modules/a/node_modules/@b/c": {"version": "4.5.6"},
		"node_modules/without": {"version": "0.1.2"},
		"node_modules/vitest": {"version": "7.8.9", "dev": true}}}`)
	write(t, dir, "node_modules/react/LICENSE", "react's")
	write(t, dir, "node_modules/react/lib/hash.js", "// Copyright 2011 Ana")
	write(t, dir, "node_modules/react/node_modules/c/c.js", "// Copyright 2011 another package")
	write(t, dir, "node_modules/a/node_modules/@b/c/LICENCE.txt", "c's")
	write(t, dir, "node_modules/without/index.js", "/* no licence */")
	known := map[string]string{"without": "known"}
	parts, err := npmParts(dir, known)
	if err != nil || len(parts) != 4 || !slices.Contains(parts, part{"react 1.2.3", "Copyright 2011 Ana"}) {
		t.Fatal(parts, err)
	}
	if text, _ := find(parts, "react"); text != "react's" {
		t.Errorf("react: %q", text)
	}
	if text, _ := find(parts, "@b/c"); text != "c's" {
		t.Errorf("@b/c: %q", text)
	}
	if text, _ := find(parts, "without"); text != "known" {
		t.Errorf("without: %q", text)
	}
	if err := os.Remove(filepath.Join(dir, "node_modules/react/LICENSE")); err != nil {
		t.Fatal(err)
	}
	if _, err := npmParts(dir, known); err == nil || !strings.Contains(err.Error(), "react") {
		t.Errorf("a package without a licence: %v", err)
	}
}

func TestTogether(t *testing.T) {
	got := together([]part{{"b 1", "same"}, {"c 1", "other"}, {"a 1", "same"}})
	if a, c := strings.Index(got, "a 1\nb 1\n\nsame"), strings.Index(got, "c 1\n\nother"); a < 0 || c < a {
		t.Errorf("got %q", got)
	}
	// Two builds of the same code have to be the same.
	several := []part{{"a 1", "6"}, {"a 1", "5"}, {"a 1", "4"}, {"a 1", "3"}, {"a 1", "2"}, {"a 1", "1"}}
	for range 10 {
		if again := together(several); again != together(several) {
			t.Fatalf("another order each time: %q", again)
		}
	}
}

func write(t *testing.T, dir, name, text string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}
