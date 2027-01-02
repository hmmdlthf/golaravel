package papers

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/brandkit"
	"github.com/hmmdlthf/golaravel/pkg/signing"
)

// SiteOptions configure the page where documents are read, printed and
// signed by the other side. Key, Path and From are required.
type SiteOptions struct {
	// Key signs the links.
	Key []byte
	// Path is where the app serves the Site, for GET and POST.
	Path string
	// From is who an owner is, and their brand color.
	From func(ctx context.Context, owner string) (name, color string, err error)
	// Sheet is the letterhead of a document (nil: none).
	Sheet func(ctx context.Context, owner string, d *Document) (*brandkit.Sheet, error)
	// CheckURL is the address of the check page for a code (Book.Check), for
	// the QR code. "" leaves the code out.
	CheckURL func(ctx context.Context, owner, code string) string
	// Disk, Dir and ClientIP are as in signing.SiteOptions. The disk keeps
	// signed papers, so it must be private.
	Disk, Dir string
	ClientIP  func(r *http.Request) string
}

// Site is that page. Mount it at Path.
type Site struct{ *signing.Site }

// SignTTL is how long the other side can open a link to sign.
const SignTTL = 60 * 24 * time.Hour

// Site makes the page of this book's documents.
func (b *Book) Site(o SiteOptions) (*Site, error) {
	if o.From == nil {
		return nil, errors.New("papers: From is required")
	}
	if o.Dir == "" {
		o.Dir = "papers"
	}
	page, err := signing.NewSite(signing.SiteOptions{Key: o.Key, Path: o.Path, Disk: o.Disk, Dir: o.Dir, ClientIP: o.ClientIP, Now: b.o.Now,
		Load: func(ctx context.Context, ref signing.Ref) (*signing.Document, error) {
			d, err := b.Document(ctx, ref.Scope, ref.ID)
			if errors.Is(err, ErrNotFound) || err == nil && !ref.ReadOnly && (d.Other == nil || d.State == Draft || d.State == Waiting) {
				return nil, signing.ErrNotFound // the other side sees what is finished
			}
			if err != nil {
				return nil, err
			}
			return b.sheet(ctx, o, ref.Scope, d)
		},
		Sign: func(ctx context.Context, ref signing.Ref, _ *signing.Document, s *signing.Signature) error {
			_, err := b.Sign(ctx, ref.Scope, ref.ID, s)
			return err
		}})
	if err != nil {
		return nil, err
	}
	return &Site{page}, nil
}

func (b *Book) sheet(ctx context.Context, o SiteOptions, owner string, d *Document) (*signing.Document, error) {
	from, color, err := o.From(ctx, owner)
	if err != nil {
		return nil, err
	}
	check := ""
	if o.CheckURL != nil && d.Check {
		check = o.CheckURL(ctx, owner, b.CheckCode(owner, d.ID))
	}
	out, err := b.Page(ctx, owner, d, from, check)
	if err != nil {
		return nil, err
	}
	out.Color = color
	if o.Sheet != nil {
		if out.Sheet, err = o.Sheet(ctx, owner, d); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ReadLink opens a document to read and print, drafts too, for the owner's
// own people.
func (s *Site) ReadLink(base, owner, id string) string {
	return s.Link(base, signing.Ref{ID: id, Scope: owner, ReadOnly: true}, 12*time.Hour)
}

// SignLink opens a finished document for the other side, to read and sign
// for SignTTL.
func (s *Site) SignLink(base, owner string, d *Document) string {
	ref := signing.Ref{ID: d.ID, Scope: owner}
	if d.Other != nil {
		ref.Name = d.Other.Name
	}
	return s.Link(base, ref, SignTTL)
}
