package app

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
)

// Saved is what has come of secrets that were to go into a file.
type Saved struct {
	File     string   `json:"file"`
	Saved    int      `json:"saved"`
	Left     []string `json:"left"`     // not there, disabled, or a certificate's
	Formulas int      `json:"formulas"` // how many of them Excel would take for a formula
	Refused  string   `json:"refused"`  // why ImportSecrets would not take the file
}

// ExportSecrets saves the current values of some secrets in a CSV file as
// ImportSecrets reads it, if the user says yes and chooses a place for it. It
// returns nil if they don't. The file has all that the question was about, or
// there is none. Only one that belongs to a certificate by the time it is read
// is left out then.
func (s *Service) ExportSecrets(ctx context.Context, vault string, names []string) (*Saved, error) {
	if err := s.secretFile(); err != nil {
		return nil, err
	}
	c, err := s.with(ctx, vault)
	if err != nil {
		return nil, err
	}
	wanted := map[string]bool{}
	for _, name := range names {
		if err := azure.CheckItem(name, ""); err != nil {
			return nil, s.fail(c, err)
		}
		wanted[strings.ToLower(name)] = true
	}
	list, err := c.azure.List(vault, azure.Secret)
	if err != nil {
		return nil, s.fail(c, err)
	}
	var all, kept []string
	for list.More() {
		page, err := list.Next(ctx)
		if err != nil {
			return nil, s.fail(c, err)
		}
		for _, i := range page {
			switch key := strings.ToLower(i.Name); {
			case !wanted[key]:
				continue
			case i.Enabled && !i.Managed:
				all = append(all, i.Name)
			default:
				kept = append(kept, i.Name)
			}
			delete(wanted, strings.ToLower(i.Name))
		}
	}
	if len(all) == 0 {
		return nil, s.fail(c, errors.New("there are no secrets to save: none of these can be read"))
	}
	// What the vault does not have is not in the question: the page could have
	// made it up.
	done := &Saved{Saved: len(all), Left: kept}
	for _, name := range names {
		if key := strings.ToLower(name); wanted[key] {
			done.Left = append(done.Left, name)
			delete(wanted, key)
		}
	}

	what, them := fmt.Sprintf("%d secrets", len(all)), "them"
	if len(all) == 1 {
		what, them = all[0], "it"
	}
	q := Question{"Save " + what + " to a file?", fmt.Sprintf("From %s: %s.\nThe file is not protected: anyone who can open the file can read %s.", vault, some(all), them), "Save"}
	if len(kept) > 0 {
		q.Text += "\nLeft out, because they are disabled or belong to a certificate: " + some(kept) + "."
	}
	if yes, err := s.confirmed(ctx, c, q); !yes || err != nil {
		return nil, s.fail(c, err)
	}

	var file bytes.Buffer
	w := csv.NewWriter(&file)
	_ = w.Write([]string{"name", "value", "content type"}) // a buffer takes everything
	for _, name := range all {
		now, err := s.current()
		if err != nil {
			return nil, err
		}
		if now != c {
			return nil, s.fail(c, errMeanwhile)
		}
		value, about, err := c.azure.TypedSecret(ctx, vault, name, "")
		if err != nil {
			return nil, s.fail(c, fmt.Errorf("%s: %w", name, err))
		}
		// The list has called it a plain secret. Only this answer says what it
		// is now, and a certificate's secret holds the private key.
		if about.Managed {
			done.Saved--
			done.Left = append(done.Left, name)
			continue
		}
		if isFormula(value.Reveal()) || isFormula(about.ContentType) {
			done.Formulas++
		}
		_ = w.Write([]string{name, value.Reveal(), about.ContentType})
	}
	w.Flush()
	if done.Saved == 0 {
		return nil, s.fail(c, fmt.Errorf("there are no secrets to save: what was to be saved belongs to a certificate by now (%s)", some(all)))
	}
	if _, err := parseSecrets(file.Bytes()); err != nil {
		done.Refused = err.Error()
	}
	path, err := s.export(ctx, c, "Save secrets from "+vault, strings.ToLower(vault)+".csv", file.Bytes())
	if path == "" {
		return nil, s.fail(c, err)
	}
	done.File = filepath.Base(path)
	return done, nil
}

// isFormula tells whether a program for tables would compute a text instead of
// showing it. Whoever can write to a vault could have one send the others away.
func isFormula(text string) bool {
	return text != "" && strings.ContainsRune("=+-@\t\r", rune(text[0]))
}
