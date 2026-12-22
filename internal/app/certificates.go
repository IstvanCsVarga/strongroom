package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
)

// Creation is what has become of a certificate that Azure was asked to make.
type Creation struct {
	Outcome azure.Making `json:"outcome"`
	Item    *azure.Item  `json:"item"`    // the certificate, if it is there
	Message string       `json:"message"` // all of that in words
}

// CreateCertificate asks Azure for a certificate that signs itself, if the
// user says yes: for a common name and host names, valid for so many months,
// with an RSA key of a size or an EC key on a curve. It returns nil if the
// user says no. The window is not taken at its word: nobody is asked about a
// certificate that Strongroom does not make. A name that has a certificate
// gets no new version this way.
//
// Azure makes a certificate in the background. What has become of it when
// Strongroom stops looking is no error: the certificate is there, Azure could
// not make it, somebody has stopped it, Azure is still at it, it has begun
// and nobody has seen how that went, or Azure has made it and has not shown
// it.
func (s *Service) CreateCertificate(ctx context.Context, vault string, spec azure.CertificateSpec) (*Creation, error) {
	c, err := s.with(azure.ForChange(ctx), vault)
	if err != nil {
		return nil, err
	}
	if err := azure.CheckCertificate(spec); err != nil {
		return nil, s.fail(c, err)
	}
	// A second one that is asked about while this one is on its way would
	// find the name free as well, and the certificate would get two versions.
	done, err := s.only(vault, azure.Certificate, spec.Name, "created")
	if err != nil {
		return nil, s.fail(c, err)
	}
	defer done()
	// The common name is the only text here that the window can make up, so
	// it stands in quotes. Its characters are checked, and none of them ends
	// the quotes.
	q := Question{Title: "Create the certificate " + spec.Name + "?", Action: "Create"}
	q.Text = fmt.Sprintf("In %s, for %q, with %s. It signs itself: no certificate authority stands behind it.", vault, spec.CommonName, sized(spec.Key()))
	months := "1 month"
	if spec.Months != 1 {
		months = strconv.Itoa(spec.Months) + " months"
	}
	q.Text += "\nIt is valid for " + months + " and is switched on at once. Azure renews it by itself when 80% of that time is over, with a new key." +
		"\nIts private key can be exported as a PKCS #12 file by whoever may read the secrets of " + vault + "."
	// The host names come from the window as well, and there can be many
	// long ones. They come last, so that they push nothing out of sight
	// that Strongroom itself says.
	switch len(spec.Names) {
	case 0:
		q.Text += "\nIt is for no host names."
	case 1:
		q.Text += "\nIt is for the host name " + spec.Names[0] + "."
	default:
		q.Text += "\nIt is for the host names " + strings.Join(spec.Names, ", ") + "."
	}
	if yes, err := s.confirmed(ctx, c, q); !yes || err != nil {
		return nil, s.fail(c, err)
	}
	got, err := c.azure.CreateCertificate(ctx, vault, spec)
	if err != nil {
		return nil, s.fail(c, err)
	}
	made := &Creation{Outcome: got.State}
	switch got.State {
	case azure.Made:
		made.Item, made.Message = &got.Item, "Azure has made the certificate "+spec.Name+"."
		// The window shows it before a list has had it.
		c.mu.Lock()
		c.learn(strings.ToLower(vault), got.Item)
		c.mu.Unlock()
	case azure.Failed:
		made.Message = "Azure could not make the certificate " + spec.Name + ", and does not say why."
		if got.Why != "" {
			made.Message = "Azure could not make the certificate " + spec.Name + ". It says: " + got.Why
		}
	case azure.Cancelled:
		made.Message = "Somebody has stopped Azure while it made the certificate " + spec.Name + ", so it is not there."
	case azure.InProgress:
		made.Message = "Azure is still making the certificate " + spec.Name + ". Look at the certificates of " + vault + " again in a while."
	case azure.Unshown:
		made.Message = "Azure has made the certificate " + spec.Name + ", but did not show it afterwards. Look at the certificates of " + vault + " once more."
	default:
		// Azure has not said that it is still at it, so Strongroom does not.
		made.Message = "Azure has begun to make the certificate " + spec.Name + ", and Strongroom could not see how that went. Look at the certificates of " + vault + " again in a while."
	}
	return made, nil
}

// keepFile is how long a file that was chosen for an import is kept after it
// was last used. The window can use it without the user: an import with a
// wrong password asks nobody. So keepFileAtMost is how long it is kept after
// it was chosen, however often it is used.
const (
	keepFile       = 5 * time.Minute
	keepFileAtMost = 15 * time.Minute
)

// chosenFile is a file with a certificate that the user has chosen for an
// import. It holds a private key, so a session keeps one of them, for the
// vault that it was chosen for, and not for long. Once it is not kept any
// more, it holds nothing: an import that still waits for its answer has the
// chosenFile, and not what was in the file.
type chosenFile struct {
	vault string // in lower case
	name  string // what the file is called, or empty if that cannot be shown
	raw   []byte // what is in the file, while it is kept. Only with the mu of its connection
	drop  *time.Timer
	until time.Time // when it is kept no longer, whatever uses it
}

// keep takes f in place of the file that c has kept until now, if any. With
// nil it keeps none.
func (c *connection) keep(f *chosenFile) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.file != nil {
		c.file.drop.Stop()
		c.file.raw = nil
	}
	if c.file = f; f != nil {
		f.until = time.Now().Add(keepFileAtMost)
		f.drop = time.AfterFunc(keepFile, func() { c.drop(f) })
	}
}

// drop ends the keeping of f, if it is still the file that c keeps.
func (c *connection) drop(f *chosenFile) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.file == f {
		f.drop.Stop()
		c.file, f.raw = nil, nil
	}
}

// kept is the file that was chosen for the vault and what is in it, if c
// still has it. Using it gives it its time again, up to the end that it has
// had since it was chosen.
func (c *connection) kept(vault string) (*chosenFile, []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.file == nil || c.file.vault != strings.ToLower(vault) {
		return nil, nil
	}
	c.file.drop.Reset(min(keepFile, time.Until(c.file.until)))
	return c.file, c.file.raw
}

// CertificateFile is what the window hears about a file that the user has
// chosen for an import.
type CertificateFile struct {
	File          string `json:"file"`          // what it is called, without where it is. Empty if that cannot be shown
	Kind          string `json:"kind"`          // pfx or pem
	NeedsPassword bool   `json:"needsPassword"` // whether it opens only with a password
}

// ChooseCertificateFile lets the user choose a file that holds a certificate
// with its private key, for an import into the vault: a PKCS #12 file or PEM.
// It returns nil if they choose none. Go reads the file and keeps it for
// ImportCertificate, so that a password can be typed again without choosing
// once more. The window never has the file: it hears what the file is called
// and what it needs, and nothing that it could ask for another file with.
//
// One file is kept at a time, for this vault and this session, for a few
// minutes after it was last used, and for no longer than a quarter of an hour
// in all. A new choice takes its place, also one that Strongroom cannot use.
// Where Strongroom opens no dialog, because one has just closed or a question
// is open, there is no new choice: the window hears that as azure.NotNow, and
// goes on showing the file that is kept.
func (s *Service) ChooseCertificateFile(ctx context.Context, vault string) (*CertificateFile, error) {
	c, err := s.with(ctx, vault)
	if err != nil || s.o.OpenPath == nil {
		return nil, err
	}
	path, err := s.openPath("Import a certificate into "+vault, ".pfx", ".p12", ".pem")
	if errors.Is(err, errAsking) || errors.Is(err, errAsked) {
		return nil, failure{&Problem{Reason: azure.NotNow, Message: err.Error()}}
	}
	if err != nil || path == "" || ctx.Err() != nil {
		return nil, s.fail(c, err)
	}
	c.keep(nil)
	raw, err := readChosen(path, azure.CertificateFileSize, "a certificate")
	if err != nil {
		// What the system says about a file is no word about the network.
		return nil, failure{&Problem{Reason: azure.Other, Message: err.Error()}}
	}
	// Without a password, to see whether it needs one.
	opened, err := azure.OpenCertificate(ctx, raw, "")
	about := &CertificateFile{File: filepath.Base(path), Kind: "pfx"}
	switch p := azure.Explain(err); {
	case p != nil && p.Reason == azure.WrongPassword: // only a PKCS #12 file has one
		about.NeedsPassword = true
	case err != nil:
		return nil, s.fail(c, err)
	case opened.PEM:
		about.Kind = "pem"
	}
	// Whoever made the file can have given it a name that looks like another.
	if !azure.Shown(about.File, 255) {
		about.File = ""
	}
	// A file is kept for the session that it was chosen in. Whoever signs out
	// is not faster than this.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != c {
		return nil, nil
	}
	c.keep(&chosenFile{vault: strings.ToLower(vault), name: about.File, raw: raw})
	return about, nil
}

// readChosen reads a file for an import, and at most one byte more of it than
// such a file can have. Its error does not say where the file is.
//
// What is called as a file is can be a pipe or a device, and nobody knows
// when what comes out of one ends: opening a pipe waits already. So it reads
// a file that the system keeps as one, and nothing else. what is in such a
// file, as in "a certificate".
func readChosen(path string, most int64, what string) ([]byte, error) {
	if info, err := os.Stat(path); err == nil && !info.Mode().IsRegular() {
		return nil, errors.New("Strongroom reads " + what + " from a file, and what was chosen is something else, such as a folder or a pipe")
	}
	f, err := os.Open(path)
	var raw []byte
	if err == nil {
		defer f.Close()
		raw, err = io.ReadAll(io.LimitReader(f, most+1))
	}
	if inPath := (*fs.PathError)(nil); errors.As(err, &inPath) {
		err = inPath.Err
	}
	if err != nil {
		return nil, fmt.Errorf("the file cannot be read: %w", err)
	}
	return raw, nil
}

// ImportCertificate sends the certificate and the private key of the file
// that ChooseCertificateFile has kept for the vault to Azure, under a name
// that has no certificate, if the user says yes. It returns nil if they say
// no. The password opens the file, if it needs one. It goes to Azure with a
// PKCS #12 file, which Azure cannot open without it, and nowhere else: not
// into the question, an error or a log, and Strongroom does not keep it.
//
// A password that does not open the file is a problem of its own, and so is
// a file that is not kept any more, also one whose time has ended while the
// question was open. The file stays after a no, after a wrong password and
// after Azure's no. Once Azure has it, or may have it, it is kept no longer.
func (s *Service) ImportCertificate(ctx context.Context, vault, name, password string) (*azure.Item, error) {
	c, err := s.with(azure.ForChange(ctx), vault)
	if err != nil {
		return nil, err
	}
	if err := azure.CheckItem(name, ""); err != nil {
		return nil, s.fail(c, err)
	}
	// As for a new certificate: a second one would find the name free as well.
	done, err := s.only(vault, azure.Certificate, name, "imported")
	if err != nil {
		return nil, s.fail(c, err)
	}
	defer done()
	f, q, err := s.asksToImport(ctx, c, vault, name, password)
	if err != nil {
		return nil, err
	}
	if yes, err := s.confirmed(ctx, c, q); !yes || err != nil {
		return nil, s.fail(c, err)
	}
	// The yes is for the file that the question was about, if that is still
	// kept. It is opened once more: what is in it and the password are the
	// same, and so is what they give.
	again, raw := c.kept(vault)
	if again != f {
		return nil, noFile(vault)
	}
	file, err := azure.OpenCertificate(ctx, raw, password)
	if err != nil {
		return nil, s.fail(c, err)
	}
	i, err := c.azure.ImportCertificate(ctx, vault, name, file)
	if p := azure.Explain(err); p == nil || p.Reason == azure.Unsure {
		c.drop(f)
	}
	if err != nil {
		return nil, s.fail(c, err)
	}
	// The window shows it before a list has had it.
	c.mu.Lock()
	c.learn(strings.ToLower(vault), i)
	c.mu.Unlock()
	return &i, nil
}

// noFile is the problem of an import whose file is not kept any more.
func noFile(vault string) error {
	return failure{&Problem{Reason: azure.NoFile, Message: "Strongroom has no file for " + vault + " any more. Choose the file again"}}
}

// asksToImport opens the file that c keeps for the vault with the password, and
// returns the question about its import and which file it is about. It does
// not return what the file holds. The question can stay open for as long as
// the user likes, and meanwhile the time of the file can end, and so can its
// session: then nothing is to hold what was in it.
func (s *Service) asksToImport(ctx context.Context, c *connection, vault, name, password string) (*chosenFile, Question, error) {
	f, raw := c.kept(vault)
	if f == nil {
		return nil, Question{}, noFile(vault)
	}
	file, err := azure.OpenCertificate(ctx, raw, password)
	if err != nil {
		return nil, Question{}, s.fail(c, err)
	}
	from := "the file that you have chosen"
	if f.name != "" {
		from = "the file " + strconv.Quote(f.name)
	}
	// Strongroom's own words come first. What the file is called and what it
	// says stand after them, so that they cannot move them out of sight.
	// Azure lets the key of an imported certificate be exported unless the
	// request says otherwise, and this one does not.
	return f, Question{
		Title: "Import the certificate " + name + "?",
		Text: "Into " + vault + ", with its private key, which goes to Azure with it. It is switched on at once.\n" +
			"Its private key can be exported by whoever may read the secrets of " + vault + ".\n" +
			found(file) + "\nIt comes from " + from + ".\n" + described(file),
		Action: "Import",
	}, nil
}

// found says what Strongroom has found in a file, for the question about its
// import: when the certificate is valid, its thumbprint, and how many other
// certificates go with it. These are Strongroom's own words, and nobody who
// makes a file can make them up.
func found(file azure.Importable) string {
	text := "It is valid from " + file.NotBefore.Local().Format(moment) + " until " + file.NotAfter.Local().Format(moment) + "."
	switch now := time.Now(); {
	case now.After(file.NotAfter):
		text += " It has ended already."
	case now.Before(file.NotBefore):
		text += " It is not valid yet."
	}
	text += "\nIts SHA-256 thumbprint is " + file.Thumbprint + "."
	switch file.Others {
	case 0:
	case 1:
		text += "\n1 other certificate from the file goes with it."
	default:
		text += fmt.Sprintf("\n%d other certificates from the file go with it.", file.Others)
	}
	return text
}

// described says whom a file says its certificate is for, for the question
// about its import. That is made up by whoever made the file. So it stands
// in quotes that it cannot end, and only where all of it can be seen and has
// an end: see azure.Shown. What cannot be shown is left out, and the question
// says that, so it never says that a certificate has no names when it has
// some.
//
// All of it has an end too. Of the names, the question shows the first
// twelve, or fewer if they are long: as they stand in it, they have 600
// characters, which is room for the longest name that can be shown. It
// counts the others.
func described(file azure.Importable) string {
	var shown []string
	room, more, hidden := 600, 0, file.Unread // a name of a kind that Strongroom does not read cannot be shown either
	for _, name := range file.Names {
		quoted := strconv.Quote(name)
		long := utf8.RuneCountInString(quoted)
		switch {
		case !azure.Shown(name, 253):
			hidden++
		case more > 0 || len(shown) == 12 || long > room:
			more++
		default:
			shown, room = append(shown, quoted), room-long
		}
	}
	names := "no other names"
	if len(shown) > 0 {
		names = "the names " + strings.Join(shown, ", ")
		if more > 0 {
			names += fmt.Sprintf(" and %d more", more)
		}
	}
	switch {
	case len(shown) > 0 && hidden > 0:
		names += fmt.Sprintf(" and %d that cannot be shown here", hidden)
	case hidden == 1:
		names = "1 name that cannot be shown here"
	case hidden > 0:
		names = fmt.Sprintf("%d names that cannot be shown here", hidden)
	}
	switch {
	case file.Subject == "" && len(file.Names)+file.Unread == 0:
		return "The file gives the certificate no subject and no names."
	case file.Subject == "":
		return "The file gives the certificate no subject, and says that it is for " + names + "."
	case azure.Shown(file.Subject, 200):
		// A subject is written so that a quote in it has a backslash in front.
		return `The file says that the certificate is for "` + file.Subject + `", and for ` + names + "."
	}
	return "The certificate in the file has a subject that cannot be shown here, and the file says that it is for " + names + "."
}
