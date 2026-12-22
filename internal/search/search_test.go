package search

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

type item struct {
	name, contentType string
	tags              map[string]string
}

func (i item) texts() []string {
	t := []string{i.name, i.contentType}
	for k, v := range i.tags {
		t = append(t, k, v)
	}
	return t
}

var sample = []item{
	{"account-svc-release-2-kafka-bootstrap", "application/json", map[string]string{"env": "prod"}},
	{"db-connection-string-primary", "text/plain", map[string]string{"env": "staging"}},
	{"api-key-external-partner", "application/json", nil},
	{"certificate-thumbprint-auth", "text/plain", map[string]string{"file-encoding": "utf-8"}},
	{"kafka-consumer-group-id", "application/json", map[string]string{"team": "platform"}},
}

func TestMatch(t *testing.T) {
	const (
		account = "account-svc-release-2-kafka-bootstrap"
		db      = "db-connection-string-primary"
		api     = "api-key-external-partner"
		cert    = "certificate-thumbprint-auth"
		group   = "kafka-consumer-group-id"
	)
	tests := []struct {
		name, query string
		opts        Options
		want        []string
	}{
		{"empty query returns all", "", Options{}, []string{account, db, api, cert, group}},
		{"blank query returns all", "   ", Options{}, []string{account, db, api, cert, group}},
		{"substring ignores case", "KAFKA", Options{}, []string{account, group}},
		{"case sensitive miss", "Kafka", Options{CaseSensitive: true}, nil},
		{"case sensitive hit", "kafka", Options{CaseSensitive: true}, []string{account, group}},
		{"every term must match", "kafka group", Options{}, []string{group}},
		{"terms match across fields", "kafka platform", Options{}, []string{group}},
		{"matches tags", "platform", Options{}, []string{group}},
		{"matches content type", "text/plain", Options{}, []string{db, cert}},
		{"no tags is fine", "external", Options{}, []string{api}},
		{"one typo in a short term", "kfka", Options{}, []string{account, group}},
		{"two typos in a longer term", "boostrp", Options{}, []string{account}},
		{"three typos is too many", "bostrp", Options{}, nil},
		{"two letters are never fuzzy", "zb", Options{}, nil},
		{"regex simple", "kafka.*bootstrap", Options{Regex: true}, []string{account}},
		{"regex anchor", "^api-", Options{Regex: true}, []string{api}},
		{"regex character class", "release-[0-9]", Options{Regex: true}, []string{account}},
		{"regex ignores case", "^Account", Options{Regex: true}, []string{account}},
		{"regex case sensitive", "^Account", Options{Regex: true, CaseSensitive: true}, nil},
		{"regex anchors apply to each tag", "^prod$", Options{Regex: true}, []string{account}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var texts [][]string
			for _, i := range sample {
				texts = append(texts, i.texts())
			}
			found, err := Find(texts, tt.query, tt.opts)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, n := range found {
				got = append(got, sample[n].name)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("query %q: got %v, want %v", tt.query, got, tt.want)
			}
		})
	}
}

// The old app showed an empty list for a broken pattern, which looked like
// "no results". Callers need to tell the two apart.
func TestInvalidRegexIsAnError(t *testing.T) {
	for query, want := range map[string]string{
		"[invalid(": "missing closing ]: `[invalid(`",
		"kafka)":    "unexpected ): `kafka)`",
		"a**":       "invalid nested repetition operator: `**`",
	} {
		_, err := Find([][]string{{"kafka"}}, query, Options{Regex: true})
		if err == nil || err.Error() != want {
			t.Errorf("%s: got %v, want %s", query, err, want)
		}
	}
}

// Someone who types a name correctly wants that item, not everything that is
// spelled like it.
func TestTyposOnlyCountIfNothingElseMatches(t *testing.T) {
	names := [][]string{{"payments-dev"}, {"payments-rev"}, {"payments-prod"}}
	for query, want := range map[string][]int{
		"dev":           {0},
		"payments dev":  {0},
		"payments":      {0, 1, 2},
		"dex":           {0},
		"zev":           {0, 1},
		"paymnets prod": {2},
	} {
		if got, err := Find(names, query, Options{}); err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: got %v, %v; want %v", query, got, err, want)
		}
	}
}

// A typo counts as one wherever it is, also in a term with a delimiter.
func TestTyposInCompoundTerms(t *testing.T) {
	items := [][]string{{"db-connection-string-primary"}, {"db-password"}}
	for _, query := range []string{"db-conection", "connection-strng", "string.primray"} {
		if got, err := Find(items, query, Options{}); err != nil || !slices.Equal(got, []int{0}) {
			t.Errorf("%q: got %v, %v", query, got, err)
		}
	}
}

func TestSpacesInAPatternMatter(t *testing.T) {
	items := [][]string{{"keyvault"}, {"key vault"}}
	if got, err := Find(items, `key\ `, Options{Regex: true}); err != nil || !slices.Equal(got, []int{1}) {
		t.Errorf("got %v, %v", got, err)
	}
}

// Go's patterns cannot hang forever, but some are slow enough to look like it.
func TestSlowPatternsAreGivenUp(t *testing.T) {
	var items [][]string
	for i := range 5000 {
		items = append(items, []string{fmt.Sprintf("payments-service-%04d-production-connection-string", i), "text/plain", "platform-engineering"})
	}
	for _, query := range []string{"(.?){1000}x", `(\pL?\PL?.?){1000}~`} {
		start := time.Now()
		got, err := Find(items, query, Options{Regex: true})
		if err != nil && got != nil {
			t.Errorf("%s: gave up, but still returned %d items", query, len(got))
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s: took %v", query, d)
		}
	}
	// A slow machine may need more than the time there is for all of them, and
	// that says nothing about the pattern.
	few := items[:200]
	if got, err := Find(few, "production.*string$", Options{Regex: true}); err != nil || len(got) != len(few) {
		t.Errorf("a usual pattern found %d of %d, %v", len(got), len(few), err)
	}
}

func TestPastedTextIsNotSearchedFor(t *testing.T) {
	for _, o := range []Options{{}, {Regex: true}} {
		if _, err := Find([][]string{{"a"}}, strings.Repeat("a ", 200), o); err == nil {
			t.Errorf("%+v: searched for 400 characters", o)
		}
	}
}
