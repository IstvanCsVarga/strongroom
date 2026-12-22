package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
)

// DeleteKey deletes a key with all its versions, if the user says yes and it
// can be brought back. The key of a certificate goes with its certificate, and
// nobody is asked about it alone.
func (s *Service) DeleteKey(ctx context.Context, vault, name string) (bool, error) {
	return s.remove(ctx, vault, azure.Key, name)
}

// DeleteCertificate deletes a certificate with all its versions in the same
// way, and with it its key and its secret.
func (s *Service) DeleteCertificate(ctx context.Context, vault, name string) (bool, error) {
	return s.remove(ctx, vault, azure.Certificate, name)
}

func (s *Service) remove(ctx context.Context, vault string, kind azure.Kind, name string) (bool, error) {
	c, err := s.with(azure.ForChange(ctx), vault)
	if err != nil {
		return false, err
	}
	look, send := c.azure.DeletableKey, c.azure.DeleteKey
	if kind == azure.Certificate {
		look, send = c.azure.DeletableCertificate, c.azure.DeleteCertificate
	}
	what, err := look(ctx, vault, name)
	if err != nil {
		return false, s.fail(c, err)
	}
	q := Question{"Delete " + called(kind, name) + "?", "In " + vault + ", with its only version", "Delete"}
	if what.Versions > 1 {
		q.Text = fmt.Sprintf("In %s, with all %d versions", vault, what.Versions)
	}
	if kind == azure.Certificate {
		q.Text += ", and with its key and its secret. Everything that uses this certificate stops working."
	} else {
		q.Text += ". While it is deleted, whatever was encrypted with this key cannot be read, and nothing can be signed with it. Everything that uses this key stops working, such as storage, disks and databases that are encrypted with it, and may not start again by itself when the key is back."
	}
	if what.Days > 0 {
		q.Text += fmt.Sprintf("\nFor %d days it can be brought back.", what.Days)
	} else {
		q.Text += "\nFor some time it can be brought back."
	}
	if kind == azure.Key {
		q.Text += " After that it is gone for good, with whatever was encrypted with it."
		if what.Purgeable {
			q.Text += " The vault has no purge protection, so somebody who may purge can end that time sooner."
		}
	}
	if yes, err := s.confirmed(ctx, c, q); !yes || err != nil {
		return false, s.fail(c, err)
	}
	if err := send(ctx, vault, name, what); err != nil {
		return false, s.fail(c, err)
	}
	return true, nil
}

// CreateKey makes a key, if the user says yes: an RSA key of a size or an EC
// key on a curve, with a date on which it expires if spec has one. The
// question says what the key can be used for, which is what Azure is asked
// for. It returns nil if the user says no. The window is not taken at its
// word: nobody is asked about a key that Strongroom does not make. A name
// that has a key gets no new version this way.
func (s *Service) CreateKey(ctx context.Context, vault string, spec azure.KeySpec) (*azure.Item, error) {
	c, err := s.with(azure.ForChange(ctx), vault)
	if err != nil {
		return nil, err
	}
	if err := azure.CheckKey(spec); err != nil {
		return nil, s.fail(c, err)
	}
	// A second one that is asked about while this one is on its way would
	// find the name free as well, and the key would get two versions.
	done, err := s.only(vault, azure.Key, spec.Name, "created")
	if err != nil {
		return nil, s.fail(c, err)
	}
	defer done()
	q := Question{Title: "Create the key " + spec.Name + "?", Text: "In " + vault + ", as " + sized(spec) + ". It is switched on at once and can be used for: " + strings.Join(azure.Operations(spec.Kind), ", ") + ".", Action: "Create"}
	if spec.Expires != nil {
		q.Text += "\nIt expires on " + spec.Expires.Local().Format(moment) + "."
	}
	if yes, err := s.confirmed(ctx, c, q); !yes || err != nil {
		return nil, s.fail(c, err)
	}
	i, err := c.azure.CreateKey(ctx, vault, spec)
	if err != nil {
		return nil, s.fail(c, err)
	}
	// The window shows it before a list has had it.
	c.mu.Lock()
	c.learn(strings.ToLower(vault), i)
	c.mu.Unlock()
	return &i, nil
}

// NewKeyVersion gives a key a new version, if the user says yes: a key of the
// kind and the size or curve of the current version, for the same operations,
// with its tags and without dates. It returns nil if the user says no. The
// versions that are there stay.
func (s *Service) NewKeyVersion(ctx context.Context, vault, name string) (*azure.Item, error) {
	c, err := s.with(azure.ForChange(ctx), vault)
	if err != nil {
		return nil, err
	}
	// Nobody is asked about a version for the key of a certificate, nor for a
	// key of a kind that Strongroom does not make, nor for one whose new
	// version would not be like the current one.
	like, err := c.azure.Renewable(ctx, vault, name)
	if err != nil {
		return nil, s.fail(c, err)
	}
	// An EC key in a vault encrypts nothing, and what an RSA key has encrypted
	// is read with the version that did it.
	stay := "The versions that are there stay, so what was encrypted with them can still be read by whatever names their version."
	if like.Like.Kind == "EC" {
		stay = "The versions that are there stay. Signatures made with them can still be checked."
	}
	q := Question{
		Title: "Create a new version of the key " + name + "?",
		Text: "In " + vault + ", as " + sized(like.Like) + ", like the current version. Whatever uses this key without naming a version takes the new one. " +
			stay + "\nIt gets the tags of the current version, and it does not expire.",
		Action: "Create",
	}
	// Somebody may count on the date of the current version.
	if like.Expires != nil && like.Expires.After(time.Now()) {
		q.Text += "\nThe current version expires on " + like.Expires.Local().Format(moment) + ", the new one gets no date, so a rule that renews the key before that date no longer does."
	} else if like.Expires != nil {
		q.Text += "\nThe current version expired on " + like.Expires.Local().Format(moment) + ", and the new one gets no date."
	}
	if yes, err := s.confirmed(ctx, c, q); !yes || err != nil {
		return nil, s.fail(c, err)
	}
	i, err := c.azure.NewKeyVersion(ctx, vault, name, like)
	if err != nil {
		return nil, s.fail(c, err)
	}
	// As a new key: the window shows it before a list has had it.
	c.mu.Lock()
	c.learn(strings.ToLower(vault), i)
	c.mu.Unlock()
	return &i, nil
}

// sized is how a question names the kind of a key that azure.CheckKey lets
// through.
func sized(spec azure.KeySpec) string {
	if spec.Kind == "RSA" {
		return fmt.Sprintf("an RSA key of %d bits", spec.Size)
	}
	return "an EC key on the curve " + spec.Curve
}
