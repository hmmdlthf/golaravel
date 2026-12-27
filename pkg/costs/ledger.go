package costs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/books"
	"github.com/hmmdlthf/golaravel/pkg/records"
	"github.com/hmmdlthf/golaravel/pkg/taxes"
)

// What the books have of a cost follows from the cost alone: an entry for its
// last Rev, one for each payment, and the opposite of all others. So the
// books can be brought up to date again and again, also after a crash.

// Ref is what the entries of a cost point at.
func Ref(id string) string { return "cost:" + id }

const undo = "undo:"

// store saves a cost and brings the books up to date. When they can't follow
// now, Run tries again: the cost is on a list until they do.
func (c *Costs) store(ctx context.Context, owner string, x *Cost) error {
	err := c.o.Store.Put(ctx, records.Record{Owner: owner, Kind: kindUnbooked, ID: x.ID, Body: []byte("{}")})
	if err != nil && !errors.Is(err, ErrConflict) { // conflict: it is on the list
		return err
	}
	if err := c.put(ctx, owner, kindCost, x.ID, &x.version, x); err != nil {
		return err // Run finds nothing to do
	}
	if err := c.book(ctx, owner, x.ID); err != nil {
		slog.ErrorContext(ctx, "costs: the books", "id", x.ID, "error", err)
	}
	return nil
}

// book brings the books up to date with a cost as it is stored.
func (c *Costs) book(ctx context.Context, owner, id string) error {
	for range 5 {
		mark, err := c.o.Store.Get(ctx, owner, kindUnbooked, id)
		if errors.Is(err, ErrNotFound) {
			return nil // someone else did it
		}
		if err != nil {
			return err
		}
		x, err := one(ctx, c, owner, kindCost, id, (*Cost).ver)
		if err == nil {
			if err = c.sync(c.o.Scope(ctx, owner), x); err != nil {
				return err
			}
			now, err := one(ctx, c, owner, kindCost, id, (*Cost).ver)
			if err != nil {
				return err
			}
			if now.version != x.version {
				continue // changed meanwhile
			}
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		if err = c.o.Store.Delete(ctx, mark); errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) {
			err = nil
		}
		return err
	}
	return ErrConflict
}

func (c *Costs) catchUp(ctx context.Context, owner string) error {
	if owner == "" {
		return ErrNotFound
	}
	list, err := c.o.Store.List(ctx, owner, kindUnbooked)
	errs := []error{err}
	for _, r := range list {
		errs = append(errs, c.book(ctx, owner, r.ID))
	}
	return errors.Join(errs...)
}

// wanted are the entries the books should have of a cost.
func (c *Costs) wanted(x *Cost) (map[string]books.Entry, error) {
	out := map[string]books.Entry{}
	if !x.open() {
		return out, nil
	}
	what := x.Supplier
	if x.ClaimBy != nil {
		what = strings.TrimSuffix(x.ClaimBy.Name+", "+x.Supplier, ", ")
	}
	entry := func(key, date, text, ref, by string, lines ...books.Line) error {
		at, err := time.ParseInLocation(dayLayout, date, c.o.Location)
		if err != nil {
			return fmt.Errorf("costs: %s: %w", x.ID, err)
		}
		if what != "" {
			text += ": " + what
		}
		out[key] = books.Entry{Key: key, Date: at, Description: text, Ref: Ref(x.ID), Lines: lines, Party: x.To(), Reference: ref, Note: x.Note,
			By: by, Auto: true}
		return nil
	}
	lines := []books.Line{{Account: x.For, Debit: x.Amount - x.Tax, Currency: x.Currency}}
	if x.Tax > 0 {
		lines = append(lines, books.Line{Account: books.TaxPaid, Debit: x.Tax, Currency: x.Currency})
	}
	lines = append(lines, books.Line{Account: books.Payable, Credit: x.Amount, Currency: x.Currency})
	if err := entry(fmt.Sprintf("%s:%d", Ref(x.ID), x.Rev), x.Date, "Cost", x.Number, x.By, lines...); err != nil {
		return nil, err
	}
	for _, p := range x.Payments {
		if p.Undone {
			continue
		}
		lines := []books.Line{{Account: books.Payable, Debit: p.Amount, Currency: x.Currency}, {Account: p.Money, Credit: p.Amount - p.Held, Currency: x.Currency}}
		if p.Held > 0 {
			lines = append(lines, books.Line{Account: taxes.KeptAccount, Credit: p.Held, Currency: x.Currency})
		}
		err := entry(Ref(x.ID)+":paid:"+p.ID, p.Date, "Paid", p.Reference, p.By, lines...)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (c *Costs) sync(ctx context.Context, x *Cost) error {
	want, err := c.wanted(x)
	if err != nil {
		return err
	}
	const page = 200
	have := map[string]*books.JournalEntry{}
	for from := 0; ; from += page {
		list, _, err := c.o.Books.Entries(ctx, books.JournalQuery{Ref: Ref(x.ID), Limit: page, Offset: from})
		if err != nil {
			return err
		}
		for _, e := range list {
			have[e.Key] = e
		}
		if len(list) < page {
			break
		}
	}
	for key, e := range want {
		if have[key] == nil {
			if _, err := c.o.Books.Post(ctx, e); err != nil {
				return err
			}
		}
	}
	for key, e := range have {
		if _, ok := want[key]; ok || strings.HasPrefix(key, undo) || have[undo+key] != nil {
			continue
		}
		back := books.Entry{Key: undo + key, Date: e.Date, Description: "Undo: " + e.Description, Ref: e.Ref, Party: e.Party, Reference: e.Reference, By: e.By, Auto: true}
		for _, l := range e.Lines {
			back.Lines = append(back.Lines, books.Line{Account: l.Account, Debit: l.Credit, Credit: l.Debit, Currency: l.Currency, Memo: l.Memo})
		}
		if _, err := c.o.Books.Post(ctx, back); err != nil {
			return err
		}
	}
	return nil
}
