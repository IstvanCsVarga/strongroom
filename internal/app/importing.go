package app

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
)

// What a file can hold. The window has to go through all of it in one go.
const (
	importSize  = 10 << 20
	importCount = 1000
	valueSize   = 25 << 10 // what Azure takes
)

var errMeanwhile = errors.New("you have signed in to something else meanwhile")

// entry is a secret in a file.
type entry struct{ name, value, contentType string }

// Imported is what has come of a file with secrets. Each of them is in one of
// the lists, or it is the one in Failed.
type Imported struct {
	Created []string `json:"created"`
	Skipped []string `json:"skipped"` // the vault has had these already
	Deleted []string `json:"deleted"` // Azure keeps these names for deleted secrets
	Rest    []string `json:"rest"`    // not tried, because it has ended before
	// Problem is why it has ended early, if it is not that the user wanted it
	// to, and Failed the secret that it is about. Whoever has signed in to
	// something else meanwhile has no trouble with a secret.
	Failed  string   `json:"failed"`
	Problem *Problem `json:"problem"`
}

// ImportSecrets creates the secrets in a CSV file that the user chooses, if they
// say yes. It returns nil if they don't. What is in the vault stays as it is.
//
// Giving up on this call would cut off a change that is on its way, and lose
// what was done. So the window asks for an end with StopCreating instead.
func (s *Service) ImportSecrets(ctx context.Context, vault string) (*Imported, error) {
	c, err := s.current()
	if err != nil {
		return nil, err
	}
	ctx, err = c.begin(ctx, "imported", "created")
	if err != nil {
		return nil, s.fail(c, err)
	}
	defer c.end()
	// Nobody can give up on an import. So if the session has to ask Azure for
	// its list of vaults first, the import waits two minutes at most for that:
	// see azure.Wait.
	err = s.may(azure.ForChange(ctx), c, vault)
	// Whoever has stopped it meanwhile waits for no list, and is not asked for
	// a file either.
	if c.ends(0, 0) {
		return nil, nil
	}
	if err != nil || s.o.OpenPath == nil {
		return nil, err
	}
	path, err := s.openPath(ctx, c, "Import secrets into "+vault, ".csv")
	if err != nil || path == "" {
		return nil, s.fail(c, err)
	}
	entries, err := readSecrets(path)
	if err != nil {
		return nil, s.fail(c, err)
	}

	// Nobody can give up on an import, so these lists have an end of their own.
	taken, deleted := map[string]bool{}, map[string]bool{}
	all, err := c.azure.Secrets(ctx, vault)
	// A stop is looked at between two lists and between two pages of each, so
	// that nobody waits for the rest.
	if c.ends(0, 0) {
		return nil, nil
	}
	if err != nil {
		return nil, s.fail(c, err)
	}
	for _, i := range all {
		taken[strings.ToLower(i.Name)] = true
	}
	// Not every vault has these, and Azure would refuse the names anyway. A
	// vault that does not answer is another matter, and so is a list that
	// goes on and on, or that the session ends.
	gone, err := c.azure.DeletedItems(azure.ForChange(ctx), vault, azure.Secret)
	if azure.Late(err) || azure.Endless(err) || azure.Over(err) {
		return nil, s.fail(c, err)
	}
	for _, d := range gone {
		deleted[strings.ToLower(d.Name)] = true
	}
	var fresh, there, kept []string
	var todo []entry // what the file has for the names in fresh
	odd := 0
	for _, e := range entries {
		if taken[strings.ToLower(e.name)] {
			there = append(there, e.name)
			continue
		}
		if deleted[strings.ToLower(e.name)] {
			kept = append(kept, e.name)
			continue
		}
		fresh, todo = append(fresh, e.name), append(todo, e)
		if strings.TrimSpace(e.value) != e.value {
			odd++
		}
	}
	if len(fresh) == 0 {
		return &Imported{Skipped: there, Deleted: kept}, nil
	}
	if c.ends(0, 0) {
		return nil, nil
	}

	q := Question{fmt.Sprintf("Create %d secrets?", len(fresh)), "In " + vault + ": " + some(fresh) + ".", "Create"}
	if len(fresh) == 1 {
		q.Title, q.Text = "Create "+fresh[0]+"?", "In "+vault+"."
	}
	if len(there) > 0 {
		q.Text += "\nAlready there, and left as they are: " + some(there) + "."
	}
	if len(kept) > 0 {
		q.Text += "\nLeft out, because deleted secrets or certificates have these names: " + some(kept) + "."
	}
	if odd == 1 {
		q.Text += "\n1 value begins or ends with a space or a line break."
	} else if odd > 1 {
		q.Text += fmt.Sprintf("\n%d values begin or end with a space or a line break.", odd)
	}
	if yes, err := s.confirmed(ctx, c, q); !yes || err != nil {
		return nil, s.fail(c, err)
	}
	done := &Imported{Skipped: there, Deleted: kept}
	for n, e := range todo {
		if c.ends(n, len(todo)) {
			done.Rest = fresh[n:]
			break
		}
		if now, _ := s.current(); now != c {
			done.Rest, done.Problem = fresh[n:], s.explain(c, errMeanwhile, "")
			break
		}
		s.sending.Add(1)
		_, err := c.azure.CreateSecret(ctx, vault, e.name, e.value, azure.Properties{Enabled: true, ContentType: e.contentType})
		s.sending.Add(-1)
		// A stop while it was looked at whether the name is free, or when the
		// secret was about to leave: nothing was sent for this one.
		if errors.Is(err, azure.ErrStopped) {
			done.Rest = fresh[n:]
			break
		}
		// Or the session was over before this one left, as before a secret.
		if azure.Over(err) {
			done.Rest, done.Problem = fresh[n:], s.explain(c, errMeanwhile, "")
			break
		}
		p := s.explain(c, err, "")
		switch {
		case p == nil:
			done.Created = append(done.Created, e.name)
		case p.Reason == azure.Exists: // somebody else was faster
			done.Skipped = append(done.Skipped, e.name)
		case p.Reason == azure.Deleted: // together with a certificate, or just now
			done.Deleted = append(done.Deleted, e.name)
		default:
			done.Failed, done.Problem, done.Rest = e.name, p, fresh[n+1:]
			return done, nil
		}
	}
	return done, nil
}

// some lists the first names.
func some(names []string) string {
	const most = 12
	if more := len(names) - most; more > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:most], ", "), more)
	}
	return strings.Join(names, ", ")
}

// readSecrets reads a CSV file. Its errors say where something is wrong, and
// never what is there: any part of the file can be a secret by mistake.
func readSecrets(path string) ([]entry, error) {
	b, err := readChosen(path, importSize, "secrets")
	if err != nil {
		return nil, err
	}
	return parseSecrets(b)
}

func parseSecrets(b []byte) ([]entry, error) {
	switch {
	case len(b) > importSize:
		return nil, fmt.Errorf("the file is larger than %d MB", importSize>>20)
	case !utf8.Valid(b):
		return nil, errors.New("the file is not a text in UTF-8. In Excel, save it as CSV UTF-8")
	}
	b = bytes.TrimPrefix(b, []byte("\ufeff"))
	r := csv.NewReader(bytes.NewReader(keepBreaks(b)))
	if first, _, _ := bytes.Cut(b, []byte("\n")); bytes.Contains(first, []byte(";")) && !bytes.Contains(first, []byte(",")) {
		r.Comma = ';' // as Excel writes it where numbers have a comma
	}

	heads, err := r.Read()
	at := map[string]int{}
	for i, head := range heads {
		at[strings.ToLower(strings.ReplaceAll(strings.TrimSpace(head), " ", ""))] = i
	}
	_, named := at["name"]
	_, valued := at["value"]
	kind, typed := at["contenttype"]
	if known := map[bool]int{true: 3, false: 2}[typed]; err != nil || !named || !valued || len(heads) != known {
		return nil, errors.New("the first line of the file has to name its columns: name and value, and content type if you like")
	}

	var entries []entry
	lines := map[string]bool{}
	for {
		fields, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("the file is not valid CSV: %w", err) // which only says where
		}
		if strings.Join(fields, "") == "" {
			continue // Excel leaves such lines at the end
		}
		e := entry{name: strings.TrimSpace(fields[at["name"]]), value: fields[at["value"]]}
		if typed {
			e.contentType = fields[kind]
		}
		wrong := ""
		switch key := strings.ToLower(e.name); {
		case e.name == "":
			wrong = "there is no name"
		case azure.CheckItem(e.name, "") != nil:
			wrong = "a name can have up to 127 letters, digits and hyphens"
		case lines[key]:
			wrong = "this name was there before"
		case e.value == "":
			wrong = "there is no value"
		case len(e.value) > valueSize:
			wrong = "the value is longer than the 25 KB that Azure takes"
		default:
			lines[key] = true
			if err := checkContentType(azure.Properties{}, azure.Properties{ContentType: e.contentType}); err != nil {
				wrong = err.Error()
			}
		}
		if wrong != "" {
			line, _ := r.FieldPos(0)
			return nil, fmt.Errorf("line %d: %s", line, wrong)
		}
		if entries = append(entries, e); len(entries) > importCount {
			return nil, errors.New("the file has more than 1,000 secrets")
		}
	}
	if len(entries) == 0 {
		return nil, errors.New("there are no secrets in the file")
	}
	return entries, nil
}

// keepBreaks doubles what the CSV reader takes away from a value: the first half
// of each line break of Windows.
func keepBreaks(b []byte) []byte {
	kept, quoted := make([]byte, 0, len(b)), false
	for i, c := range b {
		if c == '"' {
			quoted = !quoted
		}
		if quoted && c == '\r' && i+1 < len(b) && b[i+1] == '\n' {
			kept = append(kept, c)
		}
		kept = append(kept, c)
	}
	return kept
}
