package main

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// short names what a plan runs, in the words of the outputs.
func short(p plan) string {
	var runs []string
	for line := range strings.Lines(p.outputs()) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch value {
		case "true":
			runs = append(runs, name)
		case "false", "[]":
		default:
			runs = append(runs, name+"="+value)
		}
	}
	return strings.Join(runs, " ")
}

const (
	three = "checks linux macos windows"
	all   = `checks linux linux_arm macos macos_intel windows windows_arm codeql=["go","go-windows","go-darwin","javascript-typescript","actions"]`
)

func TestWhatAChangeRuns(t *testing.T) {
	for _, c := range []struct {
		name  string
		files []string
		want  string
	}{
		{"nothing", nil, ""},
		{"documents", []string{"README.md", "AGENTS.md", "docs/threat-model.md", "docs/images/dark.png"}, ""},
		{"what only GitHub reads", []string{
			".github/PULL_REQUEST_TEMPLATE.md", ".github/ISSUE_TEMPLATE/bug.yml", ".github/CODEOWNERS",
			".github/release.yml", ".github/dependabot.yml", ".gitignore",
		}, ""},

		{"the page", []string{"frontend/src/App.tsx"}, three + ` codeql=["javascript-typescript"]`},
		{"what the page is built from", []string{"frontend/package-lock.json"}, three + ` codeql=["javascript-typescript"]`},
		{"Go for every system", []string{"internal/app/changes.go"}, three + ` codeql=["go"]`},
		{"Go for two systems", []string{"internal/auth/cli_unix.go"}, three + ` codeql=["go"]`},
		{"what the tests of the window read", []string{"testdata/hostile.js"}, three + ` codeql=["go","javascript-typescript"]`},
		{"the page and Go", []string{"frontend/src/api.ts", "backend.go"}, three + ` codeql=["go","javascript-typescript"]`},

		{"Go for macOS", []string{"native_darwin.go"}, `checks macos macos_intel codeql=["go-darwin"]`},
		{"a test for macOS", []string{"window_darwin_test.go"}, "checks macos macos_intel"},
		{"the package for macOS", []string{"build/darwin/Info.plist"}, "checks macos macos_intel"},
		{"Go for Windows", []string{"internal/auth/cli_windows.go"}, `checks windows windows_arm codeql=["go-windows"]`},
		{"a test for Windows", []string{"build/windows/store_test.go"}, "checks windows windows_arm"},
		{"the packages for Windows", []string{"build/windows/installer.nsi", "build/windows/store/AppxManifest.xml"}, "checks windows windows_arm"},
		{"Go for Linux", []string{"internal/auth/tokens_linux.go"}, `checks linux linux_arm codeql=["go"]`},
		{"a test for Linux", []string{"mouse_linux_test.go"}, "checks linux linux_arm"},
		{"a folder for Linux", []string{"internal/clipboard/linux/wayland.go"}, `checks linux linux_arm codeql=["go"]`},
		{"a test in the folder for Linux", []string{"internal/clipboard/linux/board_test.go"}, "checks linux linux_arm"},
		{"the packages for Linux", []string{"build/linux/nfpm.yaml"}, "checks linux linux_arm"},
		{"two systems", []string{"native_darwin.go", "native_windows.go"}, `checks macos macos_intel windows windows_arm codeql=["go-windows","go-darwin"]`},
		{"one system and all", []string{"native_darwin.go", "main.go"}, `checks linux macos macos_intel windows codeql=["go","go-darwin"]`},
		{"a test for every system", []string{"internal/app/changes_test.go"}, three},
		{"a test and what it tests", []string{"internal/app/changes_test.go", "internal/app/changes.go"}, three + ` codeql=["go"]`},

		{"a document next to code", []string{"README.md", "main.go"}, three + ` codeql=["go"]`},
		{"a file that moved", []string{"docs/notes.md", "internal/app/notes.go"}, three + ` codeql=["go"]`},
		{"Go where documents are", []string{"docs/example.go"}, three + ` codeql=["go"]`},
		{"a document in the code", []string{"internal/app/README.md"}, all},

		{"Go for one processor", []string{"internal/egress/proxy_linux_arm64.go"}, all},
		{"a test for one processor", []string{"sum_amd64_test.go"}, all},
		{"what Go is built from", []string{"go.mod"}, all},
		{"the sums of that", []string{"go.sum"}, all},
		{"how it is built", []string{"Taskfile.yml"}, all},
		{"how it is packaged", []string{"build/config.yml"}, all},
		{"this program", []string{"build/changes/main.go"}, all},
		{"what writes the notices of the packages", []string{"build/notices/main.go"}, all},
		{"a workflow", []string{".github/workflows/build.yml"}, all},
		{"what the workflows set up", []string{".github/setup/action.yml"}, all},
		{"a licence that goes into the packages", []string{"LICENSE"}, all},
		{"the keys that releases are signed with", []string{"internal/update/signers"}, all},
		{"line endings", []string{".gitattributes"}, all},
		{"what nobody has sorted", []string{"something/new.txt"}, all},
		{"a name that git has put in quotes", []string{`"docs/\303\244.md"`}, all},
		{"a document and what nobody has sorted", []string{"README.md", "new"}, all},
	} {
		if got := short(planFor(c.files)); got != c.want {
			t.Errorf("%s, %q:\n got %s\nwant %s", c.name, c.files, got, c.want)
		}
	}
}

func TestEverything(t *testing.T) {
	if got := short(everything()); got != all {
		t.Errorf("got %s\nwant %s", got, all)
	}
}

// A name that only one side knows would be empty for the other, and a job that
// asks for it would then always run, or its second processor never.
func TestTheWorkflowsReadWhatIsWritten(t *testing.T) {
	var written []string
	for line := range strings.Lines(everything().outputs()) {
		name, _, _ := strings.Cut(line, "=")
		written = append(written, name)
	}

	var read []string
	for _, file := range []string{"build.yml", "codeql.yml"} {
		text := workflow(t, file)
		asked := regexp.MustCompile(`needs\.changes\.outputs\.(\w+)`).FindAllStringSubmatch(text, -1)
		if len(asked) == 0 {
			t.Errorf("%s asks nothing of what this program says", file)
		}
		for _, found := range asked {
			name := found[1]
			read = append(read, name)
			if !slices.Contains(written, name) {
				t.Errorf("%s asks for %q, which this program does not write: it writes %q", file, name, written)
			}
			// What a job asks for comes from the job "Changes", which has to pass it on.
			if !strings.Contains(text, name+": ${{ steps.sort.outputs."+name+" }}") {
				t.Errorf("%s: the job Changes does not pass %q on", file, name)
			}
		}
		// Whoever waits for "true" does not run when the name is not known.
		if wrong := regexp.MustCompile(`needs\.changes\.outputs\.\w+ *[!=]= *'true'`).FindString(text); wrong != "" {
			t.Errorf("%s: %s: a job has to run unless the answer is 'false'", file, wrong)
		}
	}
	for _, name := range written {
		if !slices.Contains(read, name) {
			t.Errorf("no job asks for %q", name)
		}
	}
}

// Branch protection only waits for the job CI. A job that it does not wait for
// could fail without anybody being stopped.
func TestCIWaitsForEveryJob(t *testing.T) {
	lastJobWaitsForAll(t, "build.yml", "ci", 8, ciJob)
	// The step of ci has no shell of its own.
	if !strings.Contains(workflow(t, "build.yml"), "\ndefaults:\n  run:\n    shell: bash\n") {
		t.Error("build.yml has no shell that fails if one side of a pipe does")
	}
}

// The same for the readings of CodeQL. It also fails for what a reading of a
// pull request has found.
func TestScansWaitsForEveryJob(t *testing.T) {
	lastJobWaitsForAll(t, "codeql.yml", "scans", 3, scansJob)
	// A run for an older commit that reports late would say what the newest
	// one has found.
	if !strings.Contains(workflow(t, "codeql.yml"), "\nconcurrency:\n  group: ${{ github.workflow }}-${{ github.ref }}\n  cancel-in-progress: ${{ github.event_name == 'pull_request' }}\n") {
		t.Error("codeql.yml lets two runs of one pull request go on side by side")
	}
}

// lastJobWaitsForAll is about the job that a merge waits for: it is the last
// one of its workflow, waits for all the others, and is word for word what is
// written here. So whoever changes it has to change it here as well, and
// nothing gets into it by the way that lets a failure pass.
func lastJobWaitsForAll(t *testing.T, file, id string, least int, want string) {
	t.Helper()
	_, jobs, _ := strings.Cut(workflow(t, file), "\njobs:\n")
	var names []string
	for _, found := range regexp.MustCompile(`(?m)^  ([^\s#][^:]*):`).FindAllStringSubmatch(jobs, -1) {
		names = append(names, found[1])
	}
	if len(names) < least || names[len(names)-1] != id {
		t.Fatalf("the jobs are %q, and the last one is not %s", names, id)
	}
	last := jobs[strings.Index(jobs, "\n  "+id+":\n")+1:]
	if got, want := strings.Split(last, "\n"), strings.Split(want, "\n"); !slices.Equal(got, want) {
		for i := range got {
			if i >= len(want) || got[i] != want[i] {
				t.Errorf("%s is not what it was, from its line %d: %q", id, i+1, got[i])
				break
			}
		}
		if len(got) < len(want) {
			t.Errorf("%s has lost its end", id)
		}
	}
	needs := regexp.MustCompile(`(?m)^    needs: \[(.*)\]$`).FindStringSubmatch(last)
	if needs == nil {
		t.Fatalf("%s does not say what it waits for", id)
	}
	if got, want := strings.Split(needs[1], ", "), names[:len(names)-1]; !slices.Equal(got, want) {
		t.Errorf("%s waits for %q\nand the jobs are %q", id, got, want)
	}
}

const ciJob = `  ci:
    name: CI
    needs: [changes, checks, linux, macos, installer, store, windows]
    if: ${{ always() }}
    runs-on: ubuntu-24.04
    timeout-minutes: 5
    permissions:
      actions: read # for the list of the jobs of this run
    steps:
      - run: |
          echo "$NEEDS"
          jq -e 'all(.[]; .result == "success" or .result == "skipped")' <<< "$NEEDS"
          # GitHub's own list as well. It once cancelled a job for which it had
          # found no runner, and this job was told nothing of it.
          gh api --paginate "repos/$GITHUB_REPOSITORY/actions/runs/$GITHUB_RUN_ID/attempts/$GITHUB_RUN_ATTEMPT/jobs?per_page=100" \
            --jq '.jobs[] | select(.status == "completed") | "\(.conclusion) \(.name)"' | tee jobs
          if [ ! -s jobs ] || grep -v -E '^(success|skipped) ' jobs; then exit 1; fi
        env:
          NEEDS: ${{ toJSON(needs) }}
          GH_TOKEN: ${{ github.token }}
`

const scansJob = `  scans:
    name: Scans
    needs: [changes, analyze]
    if: ${{ always() }}
    runs-on: ubuntu-24.04
    timeout-minutes: 5
    permissions:
      actions: read # for the list of the jobs of this run
      security-events: read # for what the readings have found
    steps:
      - run: |
          echo "$NEEDS"
          jq -e 'all(.[]; .result == "success" or .result == "skipped")' <<< "$NEEDS"
          # GitHub's own list as well, as in the build.
          gh api --paginate "repos/$GITHUB_REPOSITORY/actions/runs/$GITHUB_RUN_ID/attempts/$GITHUB_RUN_ATTEMPT/jobs?per_page=100" \
            --jq '.jobs[] | select(.status == "completed") | "\(.conclusion) \(.name)"' | tee jobs
          if [ ! -s jobs ] || grep -v -E '^(success|skipped) ' jobs; then exit 1; fi
          # A reading passes whatever it finds, so this is where a finding
          # stops a merge. GitHub's check CodeQL shows what it is.
          if [ "$EVENT" = pull_request ] && grep -q '^success Analyze (' jobs; then
            list() { gh api --paginate "repos/$GITHUB_REPOSITORY/code-scanning/$1&tool_name=CodeQL&per_page=100" --jq "$2"; }
            # GitHub lists the newest reading first. Of each kind that this run
            # has read, the newest must be of this commit. Otherwise the list
            # of findings is not complete yet, or is that of another commit.
            list "analyses?ref=$GITHUB_REF&sort=created&direction=desc" '.[] | "\(.commit_sha) \(.category)"' \
              | awk -v sha="$GITHUB_SHA" '!seen[$2]++ && $1 == sha { print $2 }' | tee known
            if [ "$(wc -l < known)" -lt "$(grep -c '^success Analyze (' jobs)" ]; then exit 1; fi
            # What these readings have found, by number: without what the owner
            # has dismissed, and without what master has as well. Where GitHub
            # cannot tell a reading what the pull request changes, the reading
            # reports all that it finds.
            list "alerts?ref=refs/heads/$MASTER&state=open" '.[].number' | sort -u > old
            list "alerts?ref=$GITHUB_REF&state=open" ".[] | select(.most_recent_instance.commit_sha == \"$GITHUB_SHA\") | .number" | sort -u | comm -23 - old | tee found
            if [ -s found ]; then exit 1; fi
          fi
        shell: bash # so that it fails if one side of a pipe does
        env:
          NEEDS: ${{ toJSON(needs) }}
          EVENT: ${{ github.event_name }}
          MASTER: ${{ github.event.repository.default_branch }}
          GH_TOKEN: ${{ github.token }}
`

// A called workflow gets no more than its caller lets it have. If a job of
// build.yml asks for more than the release gives, GitHub starts none of the
// release's jobs, and nobody finds out before a release.
func TestTheReleaseGivesWhatTheBuildAsksFor(t *testing.T) {
	_, rest, _ := strings.Cut(workflow(t, "release.yml"), "\n  build:\n")
	caller := regexp.MustCompile(`\n  \w+:\n`).Split(rest, 2)[0]
	if !strings.Contains(caller, "    uses: ./.github/workflows/build.yml\n") {
		t.Fatalf("the job build of release.yml does not call build.yml:\n%s", caller)
	}
	given := permissions(caller)
	asked := permissions(workflow(t, "build.yml"))
	if asked["actions"] != "read" {
		t.Errorf("build.yml asks for %q, without the list of the jobs that CI reads", asked)
	}
	for what, how := range asked {
		if given[what] != how && given[what] != "write" {
			t.Errorf("build.yml asks for %s: %s, and the job build of release.yml gives %q", what, how, given)
		}
	}
}

// permissions has what the lines under each "permissions:" of a text ask for,
// and the most where two of them differ.
func permissions(text string) map[string]string {
	found := map[string]string{}
	under := "" // what a line under the last "permissions:" starts with
	for line := range strings.Lines(text) {
		if indent, rest, ok := strings.Cut(line, "permissions:"); ok && strings.TrimSpace(indent+rest) == "" {
			under = indent + "  "
			continue
		}
		if under == "" || !strings.HasPrefix(line, under) {
			under = ""
			continue
		}
		asked := regexp.MustCompile(`^ *([a-z-]+): (read|write)\b`).FindStringSubmatch(line)
		if asked != nil && found[asked[1]] != "write" {
			found[asked[1]] = asked[2]
		}
	}
	return found
}

// CodeQL reads Go as one system builds it. A reading that the workflow does not
// know would be one more for Linux under another name.
func TestCodeQLKnowsEveryReading(t *testing.T) {
	text := workflow(t, "codeql.yml")
	for _, line := range []string{
		"    runs-on: ${{ matrix.language == 'go-darwin' && 'macos-26' || 'ubuntu-24.04' }}\n",
		"      - if: matrix.language == 'go-windows'\n        run: echo GOOS=windows >> \"$GITHUB_ENV\"\n",
		"          languages: ${{ startsWith(matrix.language, 'go') && 'go' || matrix.language }}\n",
		"          category: /language:${{ matrix.language }}\n",
	} {
		if !strings.Contains(text, line) {
			t.Errorf("codeql.yml has no %q", line)
		}
	}
	_, list, _ := strings.Cut(everything().outputs(), "codeql=")
	for _, reading := range regexp.MustCompile(`"(go-[^"]*)"`).FindAllStringSubmatch(list, -1) {
		if !strings.Contains(text, "matrix.language == '"+reading[1]+"'") {
			t.Errorf("codeql.yml does not know the reading %q", reading[1])
		}
	}
}

// Nothing may have to be fetched before the first job can say what runs.
func TestSortingNeedsNothingButTheRunner(t *testing.T) {
	for _, file := range []string{"build.yml", "codeql.yml"} {
		text := workflow(t, file)
		_, rest, _ := strings.Cut(text, "\n  changes:\n")
		job := regexp.MustCompile(`\n  \w+:\n`).Split(rest, 2)[0]
		if uses := regexp.MustCompile(`uses: (\S+)`).FindAllStringSubmatch(job, -1); len(uses) != 1 || !strings.HasPrefix(uses[0][1], "actions/checkout@") {
			t.Errorf("%s: the job Changes uses %q, and may only use actions/checkout", file, uses)
		}
		for _, line := range []string{
			`          cp build/changes/main.go "$RUNNER_TEMP/changes.go"` + "\n",
			`GOTOOLCHAIN=local GOPROXY=off go run changes.go "$@"`,
		} {
			if !strings.Contains(job, line) {
				t.Errorf("%s: the job Changes has no %q", file, line)
			}
		}
		// Without it, a pipe passes when the program on its left has failed.
		if !strings.Contains(job, "        shell: bash") && !strings.Contains(text, "\ndefaults:\n  run:\n    shell: bash\n") {
			t.Errorf("%s: the job Changes does not say which shell runs it", file)
		}
	}
}

func workflow(t *testing.T, file string) string {
	t.Helper()
	text, err := os.ReadFile("../../.github/workflows/" + file)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(text), "\r\n", "\n")
}
