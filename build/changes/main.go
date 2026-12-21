// Command changes says which jobs of the build a pull request needs. It
// reads the names of the files that the pull request changes, one in a line, and
// writes the outputs of the job "Changes". With -all it says what everything
// else gets: all of them.
//
// A file that it does not know runs everything.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"path"
	"strings"
)

// plan is what has to run. The second processor of a system never runs without
// the first.
type plan struct {
	checks              bool
	linux, linuxARM     bool
	macOS, macOSIntel   bool
	windows, windowsARM bool
}

func everything() plan {
	return plan{true, true, true, true, true, true, true}
}

func planFor(files []string) plan {
	var p plan
	for _, file := range files {
		p.add(file)
	}
	return p
}

// add puts in what a change to one file has to run.
func (p *plan) add(file string) {
	name := path.Base(file)
	under := func(folder string) bool { return strings.HasPrefix(file, folder+"/") }
	// Go only builds such a file for that system, and its folder in build is
	// for that system's packages.
	only := func(system string) bool {
		return under("build/"+system) || strings.HasSuffix(name, "_"+system+".go") || strings.HasSuffix(name, "_"+system+"_test.go")
	}
	three := func() { p.checks, p.linux, p.macOS, p.windows = true, true, true, true }
	stem := strings.TrimSuffix(strings.TrimSuffix(name, ".go"), "_test")
	switch {
	case stem != name && (strings.HasSuffix(stem, "_amd64") || strings.HasSuffix(stem, "_arm64")): // Go for one processor
		*p = everything()
	case only("darwin"):
		p.checks, p.macOS, p.macOSIntel = true, true, true
	case only("windows"):
		p.checks, p.windows, p.windowsARM = true, true, true
	case only("linux"), under("internal/clipboard/linux"):
		p.checks, p.linux, p.linuxARM = true, true, true
	case under("build"): // how all of them are built and packaged, and this program
		*p = everything()
	case under("testdata"), // the tests of the window read it
		strings.HasSuffix(name, ".go"),
		under("frontend"): // every system shows the page with a web view of its own
		three()
	case under("docs"), !strings.Contains(file, "/") && strings.HasSuffix(name, ".md"):
	case under(".github/ISSUE_TEMPLATE"), file == ".github/PULL_REQUEST_TEMPLATE.md", file == ".github/CODEOWNERS",
		file == ".github/release.yml", file == ".github/dependabot.yml", file == ".gitignore": // only GitHub and git read these
	default:
		*p = everything()
	}
}

// outputs has a line for each output of the job.
func (p plan) outputs() string {
	return fmt.Sprintf("checks=%t\nlinux=%t\nlinux_arm=%t\nmacos=%t\nmacos_intel=%t\nwindows=%t\nwindows_arm=%t\n",
		p.checks, p.linux, p.linuxARM, p.macOS, p.macOSIntel, p.windows, p.windowsARM)
}

func main() {
	all := flag.Bool("all", false, "run everything, as for what is not a pull request")
	flag.Parse()
	p := everything()
	if !*all {
		var files []string
		lines := bufio.NewScanner(os.Stdin)
		for lines.Scan() {
			if lines.Text() != "" {
				files = append(files, lines.Text())
			}
		}
		if err := lines.Err(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		p = planFor(files)
	}
	fmt.Print(p.outputs())
}
