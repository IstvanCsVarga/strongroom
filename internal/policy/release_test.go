package policy

import (
	"go/build"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The demo can make up rules from a file that a variable names. The real app
// must not know that variable: whoever can set one for a program could give
// it other rules than those of the organization, or none.
func TestOnlyTheDemoKnowsItsVariable(t *testing.T) {
	// in lists the files of this package and of the app itself that name the
	// variable, in a build for a system with some tags.
	in := func(goos string, tags ...string) (files []string) {
		ctx := build.Default
		ctx.GOOS, ctx.BuildTags, ctx.CgoEnabled = goos, tags, true
		for _, dir := range []string{".", filepath.Join("..", "..")} {
			pkg, err := ctx.ImportDir(dir, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range slices.Concat(pkg.GoFiles, pkg.CgoFiles) {
				b, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(b), "STRONGROOM_DEMO_RULES") {
					files = append(files, filepath.Join(dir, name))
				}
			}
		}
		return files
	}
	for _, goos := range []string{"darwin", "linux", "windows"} {
		for _, tags := range [][]string{nil, {"production"}} {
			if files := in(goos, tags...); len(files) > 0 {
				t.Errorf("a build for %s with the tags %q knows the variable, in %q", goos, tags, files)
			}
		}
		// Or this test would look for the wrong thing.
		if files := in(goos, "demo", "production"); !slices.Equal(files, []string{"demo.go"}) {
			t.Errorf("the demo for %s reads the variable in %q, want in demo.go alone", goos, files)
		}
	}
}
