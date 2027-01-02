package signing

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/artwork"
	"github.com/hmmdlthf/golaravel/pkg/auth/signed"
	"github.com/hmmdlthf/golaravel/pkg/brandkit"
	"github.com/hmmdlthf/golaravel/pkg/imaging"
	"github.com/hmmdlthf/golaravel/pkg/storage"
)

//go:embed page.html
var pageHTML string

var pageTemplate = template.Must(template.New("page").Parse(pageHTML))

// Ref is the document a link opens, and for whom. Everything in it is part of
// the link's signature.
type Ref struct {
	// ID is the document, in the app's own terms.
	ID string
	// Scope is whose document it is, in an app with many tenants.
	Scope string
	// UserID and Name are the person the link was made for.
	UserID, Name string
	// ReadOnly links open the document without a way to sign it.
	ReadOnly bool
}

// Party is one side of the document.
type Party struct {
	// Label heads its place to sign: "For Lanka Hardware".
	Label string
	// Signature is nil until they sign.
	Signature *Signature
	// Signatures are for a side that more than one person signs for. One
	// without a Way is a named place to sign by hand.
	Signatures []*Signature
	// Stamps are the seals of this side, printed under the signatures.
	Stamps []Stamp
	// Signer is set on the party the page asks to sign.
	Signer bool
}

// State is where the signing of a document stands, for its page.
type State string

const (
	// Open: it can be signed.
	Open State = ""
	// Checking: a signed paper was sent and is being checked.
	Checking State = "checking"
	// Done: it is signed.
	Done State = "done"
	// Reading: it can only be read and printed.
	Reading State = "reading"
)

// Document is what a page shows.
type Document struct {
	Title string
	// Body is Markdown. Its Hash is what a signature is tied to.
	Body string
	// From is who the document is from, and Color their brand color.
	From, Color string
	// Sheet is the business's own head, foot and page numbers (brandkit's
	// Header.Sheet). nil prints From as a line of text.
	Sheet *brandkit.Sheet
	// Version is a line under the title, such as "Version 3, 2 January 2027".
	Version string
	Rule    Rule
	State   State
	// Note is shown on top, such as why a signed paper was sent back.
	Note    string
	Parties []Party
	// Name and Role fill in the signer's name and position.
	Name, Role string
	// AskRole asks for the signer's position.
	AskRole bool
	// Consent is the sentence the signer ticks. Empty: a standard one.
	Consent string
	// Copies are the photos or scans of a signed paper, shown under the
	// document for who checks or keeps them. Whoever has the link sees them.
	Copies []File
	// Plain leaves out the document code, and prints no note about how it was
	// signed, for a letter.
	Plain bool
	// Start is put above the Body, such as an address and a reference. It must
	// be safe HTML of the app's own.
	Start template.HTML
	// End is put under the signatures. It must be safe HTML of the app's own,
	// such as a QR code to check the document with.
	End template.HTML
	// Back is where "Back" goes. Optional.
	Back string
	// Zone is the time zone signing times are shown in (default as recorded).
	Zone *time.Location
}

// Consents, when a Document has none.
const (
	ConsentScreen = "I have read this document and agree to it. I sign it electronically, and I accept that this signature counts like one on paper."
	ConsentPaper  = "These are all the pages of this document, signed by me."
)

// SiteOptions configure a Site. Key, Path, Load and Sign are required.
type SiteOptions struct {
	// Key signs the links.
	Key []byte
	// Path is where the app serves the Site, such as "/sign", for GET and
	// POST.
	Path string
	// Load finds a document (ErrNotFound when there is none).
	Load func(ctx context.Context, ref Ref) (*Document, error)
	// Sign keeps a signature. It was checked against the document's Rule. A
	// Problem is shown to the signer; the files of a refused one are deleted.
	Sign func(ctx context.Context, ref Ref, d *Document, s *Signature) error
	// Disk and Dir are where photos and scans go (default the "local" disk, in
	// "signed"). The disk must be private.
	Disk, Dir string
	// MaxBytes is the most a signed paper may weigh (default 25 MB). The app
	// must let requests of that size reach Path.
	MaxBytes int64
	// Now is the clock (default time.Now).
	Now func() time.Time
	// ClientIP reads the signer's address (default the connection's).
	ClientIP func(r *http.Request) string
}

// Site is the page where a document is read, printed and signed. A signed
// link is the permission, so it needs no signed-in user: give links only to
// who may sign, and for a short time.
type Site struct {
	o    SiteOptions
	sign *signed.Signer
}

const (
	purposePage = "signing-page"
	purposeFile = "signing-file"
)

// NewSite checks the options.
func NewSite(o SiteOptions) (*Site, error) {
	if len(o.Key) == 0 || !strings.HasPrefix(o.Path, "/") || o.Load == nil || o.Sign == nil {
		return nil, errors.New("signing: Key, Path, Load and Sign are required")
	}
	if o.Disk == "" {
		o.Disk = "local"
	}
	if o.Dir == "" {
		o.Dir = "signed"
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = 25 << 20
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.ClientIP == nil {
		o.ClientIP = func(r *http.Request) string {
			host, _, err := net.SplitHostPort(r.RemoteAddr)
			if err != nil {
				return r.RemoteAddr
			}
			return host
		}
	}
	o.Path = strings.TrimRight(o.Path, "/")
	return &Site{o, signed.New(o.Key)}, nil
}

// MaxBytes is the largest request the Site takes.
func (s *Site) MaxBytes() int64 { return s.o.MaxBytes + 1<<20 }

// Link is a document's page. base is the app's address, or "" on the same
// host.
func (s *Site) Link(base string, ref Ref, ttl time.Duration) string {
	v := url.Values{"o": {ref.Scope}, "u": {ref.UserID}, "n": {ref.Name}}
	if ref.ReadOnly {
		v.Set("r", "1")
	}
	return s.sign.URL(strings.TrimRight(base, "/")+s.o.Path, purposePage, ref.ID, ttl, v)
}

// FileLink opens a stored photo or scan.
func (s *Site) FileLink(base string, f File, ttl time.Duration) string {
	return s.sign.URL(strings.TrimRight(base, "/")+s.o.Path, purposeFile, f.Path, ttl, url.Values{"n": {f.Name}, "t": {f.Type}})
}

// ServeHTTP serves the pages and files. Mount it at Path for GET and POST.
func (s *Site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "private, no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	claims, err := s.sign.Verify(r.URL.RawQuery, purposePage)
	if err != nil {
		if f, ferr := s.sign.Verify(r.URL.RawQuery, purposeFile); ferr == nil && r.Method == http.MethodGet {
			s.file(w, f)
			return
		} else if errors.Is(ferr, signed.ErrExpired) {
			err = ferr
		}
		msg := "This link is not valid. Please open the document again."
		if errors.Is(err, signed.ErrExpired) {
			msg = "This link has expired. Please open the document again."
		}
		http.Error(w, msg, http.StatusForbidden)
		return
	}
	ref := Ref{ID: claims.Subject, Scope: claims.Params.Get("o"), UserID: claims.Params.Get("u"), Name: claims.Params.Get("n"),
		ReadOnly: claims.Params.Get("r") == "1"}
	fail := func(err error) {
		slog.ErrorContext(r.Context(), "signing: page", "document", ref.ID, "error", err)
		http.Error(w, "This didn't work. Please try again.", http.StatusInternalServerError)
	}
	d, err := s.o.Load(r.Context(), ref)
	if errors.Is(err, ErrNotFound) {
		http.Error(w, "This document is not here any more. Please open it again from your account.", http.StatusNotFound)
		return
	}
	if err != nil {
		fail(err)
		return
	}
	if ref.ReadOnly && d.State == Open {
		d.State = Reading
	}
	var problem string
	status, way, name, role := http.StatusOK, Way(""), "", ""
	if r.Method == http.MethodPost {
		sig, err := s.submit(w, r, ref, d)
		if err == nil {
			http.Redirect(w, r, r.URL.RequestURI(), http.StatusSeeOther)
			return
		}
		if sig != nil {
			way, name, role = sig.Way, sig.Name, sig.Role
		}
		var p Problem
		switch {
		case errors.As(err, &p):
			problem = string(p)
		case errors.Is(err, ErrChanged):
			// show the text as it is now
			problem = "The document changed while you had it open. Please read it again before you sign."
			if d, err = s.o.Load(r.Context(), ref); err != nil {
				fail(err)
				return
			}
		default:
			fail(err)
			return
		}
		status = http.StatusUnprocessableEntity
	}
	var out bytes.Buffer
	nonce := rand.Text()
	v := s.view(d, ref, problem, nonce)
	if way != "" {
		v.Way = way
	}
	if name != "" {
		v.Name, v.Role = name, role
	}
	if err := pageTemplate.Execute(&out, v); err != nil {
		fail(err)
		return
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data: 'self'; script-src 'nonce-"+nonce+
		"'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.WriteHeader(status)
	_, _ = w.Write(out.Bytes())
}

// submit reads the form and hands the signature to the app. On a Problem it
// returns what was filled in too.
func (s *Site) submit(w http.ResponseWriter, r *http.Request, ref Ref, d *Document) (*Signature, error) {
	switch d.State {
	case Done:
		return nil, nil // sent twice: the page says it is signed
	case Reading, Checking:
		return nil, Problem("This document can't be signed now.")
	}
	tooBig := Problem(fmt.Sprintf("The files are too big. Together they may be at most %d MB.", s.o.MaxBytes>>20))
	r.Body = http.MaxBytesReader(w, r.Body, s.MaxBytes())
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			return nil, tooBig
		}
		return nil, Problem("The form could not be read. Please try again.")
	}
	defer func() { _ = r.MultipartForm.RemoveAll() }()
	sig := &Signature{Way: Way(r.PostFormValue("way")), Name: oneLine(r.PostFormValue("name")), Role: oneLine(r.PostFormValue("role")),
		DocHash: Hash(d.Body), UserID: ref.UserID, IP: s.o.ClientIP(r), UserAgent: cut(r.UserAgent(), 400), At: s.o.Now()}
	if r.PostFormValue("doc") != sig.DocHash {
		return sig, ErrChanged
	}
	sig.Consent = d.consent(sig.Way)
	if !d.Rule.Allows(sig.Way) {
		return sig, sig.Check(d.Rule)
	}
	if sig.Name == "" {
		return sig, Problem("Please type your full name.")
	}
	if r.PostFormValue("agree") != "1" {
		return sig, Problem("Please tick the box to agree.")
	}
	switch sig.Way {
	case Drawn:
		img, err := Ink([]byte(r.PostFormValue("drawing")))
		if err != nil {
			return sig, err
		}
		sig.Image = img
	case Paper:
		files, err := s.Store(ref, r.MultipartForm.File["files"])
		if err != nil {
			return sig, err
		}
		sig.Files = files
	}
	err := sig.Check(d.Rule)
	if err == nil {
		err = s.o.Sign(r.Context(), ref, d, sig)
	}
	if err != nil {
		s.Forget(sig.Files)
	}
	return sig, err
}

// Store keeps photos and scans of a signed paper on the private disk, for an
// app with a form of its own. Only PDF, JPEG, PNG and WebP files are taken.
func (s *Site) Store(ref Ref, in []*multipart.FileHeader) ([]File, error) {
	var out []File
	var total int64
	for _, fh := range in {
		if fh.Size == 0 && fh.Filename == "" {
			continue
		}
		total += fh.Size
	}
	if len(in) > maxFiles {
		return nil, Problem(fmt.Sprintf("Please send at most %d files.", maxFiles))
	}
	if total > s.o.MaxBytes {
		return nil, Problem(fmt.Sprintf("The files are too big. Together they may be at most %d MB.", s.o.MaxBytes>>20))
	}
	for _, fh := range in {
		if fh.Size == 0 {
			continue
		}
		f, err := s.store(ref, fh)
		if err != nil {
			s.Forget(out)
			return nil, err
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		return nil, Problem("Please add a photo or a scan of the signed pages.")
	}
	return out, nil
}

func (s *Site) store(ref Ref, fh *multipart.FileHeader) (File, error) {
	r, err := fh.Open()
	if err != nil {
		return File{}, err
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		return File{}, err
	}
	f := File{Name: cut(oneLine(path.Base(strings.ReplaceAll(fh.Filename, `\`, "/"))), 150), Size: int64(len(data))}
	ext := ""
	switch kind := imaging.Sniff(data); {
	case bytes.HasPrefix(data, []byte("%PDF-")):
		f.Type, ext = "application/pdf", ".pdf"
	case kind == imaging.JPEG, kind == imaging.PNG, kind == imaging.WebP:
		f.Type, ext = kind.MimeType(), "."+strings.TrimPrefix(kind.Ext(), ".")
	default:
		return File{}, Problem(fmt.Sprintf("%q is not a photo or a PDF. Please send JPG, PNG, WebP or PDF files.", f.Name))
	}
	sum := sha256.Sum256(data)
	f.SHA256 = hex.EncodeToString(sum[:])
	owner := Hash(ref.Scope + "\x00" + ref.ID)[:16]
	f.Path = path.Join(s.o.Dir, owner, strings.ToLower(rand.Text())+ext)
	if err := storage.Disk(s.o.Disk).Put(f.Path, data); err != nil {
		return File{}, fmt.Errorf("signing: storing a signed paper: %w", err)
	}
	return f, nil
}

// Forget deletes stored files.
func (s *Site) Forget(files []File) {
	for _, f := range files {
		if err := storage.Disk(s.o.Disk).Delete(f.Path); err != nil {
			slog.Error("signing: deleting a file", "path", f.Path, "error", err)
		}
	}
}

func (s *Site) file(w http.ResponseWriter, c *signed.Claims) {
	data, err := storage.Disk(s.o.Disk).Get(c.Subject)
	if err != nil {
		http.Error(w, "This file is not here any more.", http.StatusNotFound)
		return
	}
	h := w.Header()
	h.Set("Content-Type", c.Params.Get("t"))
	h.Set("Content-Length", strconv.Itoa(len(data)))
	h.Set("Content-Disposition", "inline; filename*=UTF-8''"+url.PathEscape(c.Params.Get("n")))
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if c.Params.Get("t") == "application/pdf" {
		h.Del("Content-Security-Policy") // browsers' PDF viewers don't open in a sandbox
	}
	_, _ = w.Write(data)
}

func (d *Document) consent(w Way) string {
	switch {
	case d.Consent != "":
		return d.Consent
	case w == Paper:
		return ConsentPaper
	}
	return ConsentScreen
}

type signatureView struct {
	Name, Role, When, How, Trace string
	Image                        template.URL
	Typed, Signed, Paper         bool
}

type stampView struct {
	Name  string
	Image template.URL
	Width string
}

type partyView struct {
	Label      string
	Signatures []signatureView
	Stamps     []stampView
}

type copyView struct {
	URL, Name string
	Picture   bool
}

type view struct {
	Copies                                                []copyView
	Title, From, Version, Note, Problem, Color, On, Nonce string
	Code, Hash, Name, Role, Back, Screen, Sheet           string
	Body                                                  template.HTML
	Parties                                               []partyView
	State                                                 State
	Way                                                   Way
	Draw, Type, Upload, AskRole                           bool
	MaxMB                                                 int64
	Paper                                                 *brandkit.Sheet
	SheetCSS                                              template.CSS
	Start, End                                            template.HTML
	Plain, ByHand                                         bool
}

// CanSign says the page shows the ways to sign.
func (v view) CanSign() bool { return v.State == Open }

// Many says there is more than one way to choose from.
func (v view) Many() bool {
	n := 0
	for _, x := range []bool{v.Draw, v.Type, v.Upload} {
		if x {
			n++
		}
	}
	return n > 1
}

func (s *Site) view(d *Document, ref Ref, problem, nonce string) view {
	v := view{Title: d.Title, From: d.From, Version: d.Version, Note: d.Note, Problem: problem, Color: d.Color, Nonce: nonce,
		Code: Code(d.Body), Hash: Hash(d.Body), Body: HTML(d.Body), Name: d.Name, Role: d.Role, Back: d.Back, State: d.State,
		Draw: d.Rule.Allows(Drawn), Type: d.Rule.Allows(Typed), Upload: d.Rule.Allows(Paper), AskRole: d.AskRole,
		Screen: d.consent(Drawn), Sheet: d.consent(Paper), MaxMB: s.o.MaxBytes >> 20}
	if v.Name == "" {
		v.Name = ref.Name
	}
	if !artwork.ValidColor(v.Color) {
		v.Color = "#1f2937"
	}
	v.On = artwork.ReadableOn(v.Color)
	switch {
	case v.Draw:
		v.Way = Drawn
	case v.Type:
		v.Way = Typed
	default:
		v.Way = Paper
	}
	for _, f := range d.Copies {
		v.Copies = append(v.Copies, copyView{s.FileLink("", f, time.Hour), f.Name, strings.HasPrefix(f.Type, "image/")})
	}
	v.Paper, v.Start, v.End, v.Plain = d.Sheet, d.Start, d.End, d.Plain
	if d.Sheet != nil {
		code := ""
		if !d.Plain {
			code = v.Code
		}
		v.SheetCSS = d.Sheet.CSS(code)
	}
	for _, p := range d.Parties {
		x := partyView{Label: p.Label}
		all := p.Signatures
		if p.Signature != nil || len(all) == 0 {
			all = append([]*Signature{p.Signature}, all...)
		}
		for _, g := range all {
			x.Signatures = append(x.Signatures, d.signature(g))
			v.ByHand = v.ByHand || g != nil && g.Way == Saved
		}
		for _, st := range p.Stamps {
			if len(st.Image) == 0 {
				continue
			}
			w := st.Width
			if w <= 0 || w > 80 {
				w = 38
			}
			x.Stamps = append(x.Stamps, stampView{st.Name, template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(st.Image)), // #nosec G203 -- a picture in base64
				strconv.FormatFloat(w, 'f', 1, 64) + "mm"})
			v.ByHand = true
		}
		v.Parties = append(v.Parties, x)
	}
	return v
}

func (d *Document) signature(g *Signature) signatureView {
	if g == nil {
		return signatureView{}
	}
	if g.Way == "" {
		return signatureView{Name: g.Name, Role: g.Role}
	}
	x := signatureView{Signed: true, Name: g.Name, Role: g.Role, Image: g.ImageURL(), Typed: g.Way == Typed, Paper: g.Way == Paper}
	at := g.At
	if d.Zone != nil {
		at = at.In(d.Zone)
	}
	x.When, x.How = at.Format("2 January 2006, 15:04 MST"), g.Way.Label()
	if d.Plain {
		x.When, x.How = at.Format("2 January 2006"), ""
	}
	if g.IP != "" && g.Way.Electronic() && !d.Plain {
		x.Trace = g.IP
	}
	return x
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
