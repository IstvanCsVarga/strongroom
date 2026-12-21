// Command notices collects the licences of what the app contains besides its
// own code: Go itself, Go modules, and what npm puts into the page.
package main

import (
	"cmp"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

const (
	app   = "github.com/IstvanCsVarga/strongroom"
	wails = "github.com/wailsapp/wails/v3"
)

//go:embed windows.txt
var leftOut string // licences that Wails should have

// part is something in the app that somebody else wrote.
type part struct{ name, text string }

func main() {
	log.SetFlags(0)
	goos := flag.String("os", runtime.GOOS, "the system that the app is for")
	out := flag.String("out", "", "the file to write")
	flag.Parse()
	parts, err := goParts(*goos)
	if err != nil {
		log.Fatal(err)
	}
	i := slices.IndexFunc(parts, func(p part) bool { return strings.HasPrefix(p.name, wails+" ") })
	page, err := npmParts("frontend", map[string]string{"@wailsio/runtime": parts[i].text})
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(*out, []byte(together(append(parts, page...))), 0o644); err != nil {
		log.Fatal(err)
	}
}

func goParts(goos string) ([]part, error) {
	texts := map[string][]string{}
	add := func(name string, more ...string) {
		for _, text := range more {
			if !slices.Contains(texts[name], text) {
				texts[name] = append(texts[name], text)
			}
		}
	}
	for _, arch := range []string{"amd64", "arm64"} {
		cmd := exec.Command("go", "list", "-e", "-deps", "-tags=production", "-json=Dir,ImportPath,Module,Standard,Root,GoFiles,CgoFiles,CFiles,HFiles,MFiles,SFiles,Error", app)
		cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+arch, "CGO_ENABLED=1")
		cmd.Stderr = os.Stderr
		found, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("go list: %w", err)
		}
		for list := json.NewDecoder(strings.NewReader(string(found))); list.More(); {
			var p struct {
				Dir, ImportPath, Root                             string
				GoFiles, CgoFiles, CFiles, HFiles, MFiles, SFiles []string
				Standard                                          bool
				Module                                            *struct {
					Path, Version, Dir string
					Replace            *struct{ Version string }
				}
				Error *struct{ Err string }
			}
			if err := list.Decode(&p); err != nil {
				return nil, err
			}
			// Such as a module that could not be fetched. Its licence would
			// be missing.
			if p.Error != nil {
				return nil, fmt.Errorf("%s: %s", p.ImportPath, p.Error.Err)
			}
			name, dir, top := "Go "+runtime.Version(), p.Root, p.Root
			switch {
			case p.Standard:
			case p.Module == nil:
				return nil, fmt.Errorf("%s belongs to no module", p.ImportPath)
			case p.Module.Path == app, p.Module.Replace != nil && p.Module.Replace.Version == "": // a folder in here
				continue
			default:
				name, dir, top = p.Module.Path+" "+p.Module.Version, p.Dir, p.Module.Dir
			}
			text, err := licences(dir, top)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			add(name, text)
			if goos == "windows" && strings.HasPrefix(name, wails+" ") {
				add(name, leftOut)
				text += leftOut
			}
			files := slices.Concat(p.GoFiles, p.CgoFiles, p.CFiles, p.HFiles, p.MFiles, p.SFiles)
			for i := range files {
				files[i] = filepath.Join(p.Dir, files[i])
			}
			others, err := unnamed(text, files)
			if err != nil {
				return nil, err
			}
			add(name, others...)
		}
	}
	var parts []part
	for name, all := range texts {
		for _, text := range all {
			parts = append(parts, part{name, text})
		}
	}
	return parts, nil
}

// npmParts reads the lock file in dir. What is only needed for building or
// testing does not count. known has the licences of packages that come without.
func npmParts(dir string, known map[string]string) ([]part, error) {
	data, err := os.ReadFile(filepath.Join(dir, "package-lock.json"))
	if err != nil {
		return nil, err
	}
	var lock struct {
		Packages map[string]struct {
			Version string
			Dev     bool
		}
	}
	if err := json.Unmarshal(data, &lock); err != nil {
		return nil, err
	}
	var parts []part
	for path, p := range lock.Packages {
		if path == "" || p.Dev {
			continue
		}
		name := path[strings.LastIndex(path, "node_modules/")+len("node_modules/"):]
		place := filepath.Join(dir, filepath.FromSlash(path))
		text := known[name]
		if text == "" {
			if text, err = licences(place, place); err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
		}
		parts = append(parts, part{name + " " + p.Version, text})
		var files []string
		err := filepath.WalkDir(place, func(path string, d fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case d.IsDir() && d.Name() == "node_modules":
				return fs.SkipDir
			case !d.IsDir() && strings.HasSuffix(path, "js"):
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		others, err := unnamed(text, files)
		if err != nil {
			return nil, err
		}
		for _, text := range others {
			parts = append(parts, part{name + " " + p.Version, text})
		}
	}
	return parts, nil
}

var licence = regexp.MustCompile(`(?i)^(licen[cs]e|copying|copyright|notice|patents)([-.](md|txt|mit|bsd|apache.*))?$`)

// licences returns the texts of all licences in dir and the folders above it, up to top.
func licences(dir, top string) (string, error) {
	var texts []string
	for {
		files, err := os.ReadDir(dir)
		if err != nil {
			return "", err
		}
		for _, f := range files {
			if f.IsDir() || !licence.MatchString(f.Name()) {
				continue
			}
			text, err := os.ReadFile(filepath.Join(dir, f.Name()))
			if err != nil {
				return "", err
			}
			texts = append(texts, strings.TrimSpace(strings.ReplaceAll(string(text), "\r\n", "\n")))
		}
		if dir == top || dir == filepath.Dir(dir) {
			break
		}
		dir = filepath.Dir(dir)
	}
	if texts == nil {
		return "", errors.New("no licence found")
	}
	return strings.Join(texts, "\n\n"), nil
}

var (
	comment = regexp.MustCompile(`(?s:/\*.*?\*/)|(?m:^[ \t]*//.*\n?)+`)
	marks   = regexp.MustCompile(`(?m)^[ \t]*(/\*+!?|\*+/|\*|//+)?[ \t]?|[ \t]*\*/$`)
	// holder is who stands in a line such as "copyright (c) 2015 by ana. all rights reserved."
	holder = regexp.MustCompile(`copyright\s+(?:\(c\)|©|\d{4})(?:\(c\)|©|[-–,\s\d])*(?:by\s+)?(.+)`)
)

// unnamed returns the comments in files that give the copyright to somebody
// whom licence does not name.
func unnamed(licence string, files []string) ([]string, error) {
	licence = strings.ToLower(licence)
	var found []string
	for _, file := range files {
		code, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		if !namesOthers(string(code), licence) {
			continue
		}
		for _, c := range comment.FindAllString(string(code), -1) {
			text := strings.TrimSpace(marks.ReplaceAllString(c, ""))
			if namesOthers(text, licence) && !slices.Contains(found, text) {
				found = append(found, text)
			}
		}
	}
	return found, nil
}

func namesOthers(text, licence string) bool {
	for line := range strings.Lines(strings.ToLower(text)) {
		if !strings.Contains(line, "copyright") {
			continue
		}
		if line := holder.FindStringSubmatch(line); line != nil {
			name, _, _ := strings.Cut(line[1], "all rights reserved")
			if !strings.Contains(licence, strings.Trim(name, " .,*/")) {
				return true
			}
		}
	}
	return false
}

// together writes every text once, below the names that it applies to.
func together(parts []part) string {
	names := map[string][]string{}
	for _, p := range parts {
		names[p.text] = append(names[p.text], p.name)
	}
	var blocks [][2]string
	for text, all := range names {
		slices.Sort(all)
		blocks = append(blocks, [2]string{strings.Join(all, "\n"), text})
	}
	slices.SortFunc(blocks, func(a, b [2]string) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a[0]), strings.ToLower(b[0])), cmp.Compare(a[1], b[1]))
	})
	var out strings.Builder
	out.WriteString("Strongroom contains work of others. Their licences follow.\n")
	for _, b := range blocks {
		fmt.Fprintf(&out, "\n%s\n\n%s\n\n%s\n", strings.Repeat("=", 80), b[0], b[1])
	}
	return out.String()
}
