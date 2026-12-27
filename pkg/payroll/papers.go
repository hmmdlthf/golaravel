package payroll

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/taxes"
)

// The lists the funds and the tax office ask for, made from paid payslips,
// and what people get when they leave.

// Employer is how the funds and the tax office know the owner.
type Employer struct {
	// Zone and Number are the employer's number in the fund (EPF: A/12345).
	Zone   string `json:"zone,omitempty"`
	Number string `json:"number,omitempty"`

	version int64
}

// Employer returns the owner's.
func (p *Payroll) Employer(ctx context.Context, owner string) (Employer, error) {
	list, err := load(ctx, p, owner, kindOffice, func(x *Employer) *int64 { return &x.version })
	if err != nil || len(list) == 0 {
		return Employer{}, err
	}
	return list[0], nil
}

// SaveEmployer changes it.
func (p *Payroll) SaveEmployer(ctx context.Context, owner string, x Employer) error {
	was, err := p.Employer(ctx, owner)
	if err != nil {
		return err
	}
	x.Zone, x.Number, x.version = strings.ToUpper(strings.TrimSpace(x.Zone)), strings.TrimSpace(x.Number), was.version
	if len(x.Zone) > 2 {
		return invalid("zone", "this is one letter, such as A")
	}
	if len(x.Number) > 12 || strings.Trim(x.Number, "0123456789") != "" {
		return invalid("number", "type only the digits")
	}
	return p.put(ctx, owner, kindOffice, kindOffice, &x.version, &x)
}

// names splits a name the way the funds want it: the last word, and the
// first letters of the others. "Perera, A.B." and "A.B. Perera" are alike.
func names(full string) (last, initials string) {
	if a, b, ok := strings.Cut(full, ","); ok {
		full = b + " " + a
	}
	words := strings.FieldsFunc(full, func(r rune) bool { return r == ' ' || r == '.' })
	if len(words) == 0 {
		return "", ""
	}
	for _, w := range words[:len(words)-1] {
		initials += string([]rune(w)[:1])
	}
	return strings.ToUpper(words[len(words)-1]), strings.ToUpper(initials)
}

// DueSheet is the list behind a Due (Due.ID): everyone a contribution or the
// tax was counted for in that month. For a fund the columns are in the order
// the Sri Lankan EPF asks for them.
func (p *Payroll) DueSheet(ctx context.Context, owner, id string) (*taxes.Sheet, error) {
	month, code, _ := strings.Cut(id, ":")
	slips, err := p.paid(ctx, owner)
	if err != nil {
		return nil, err
	}
	office, err := p.Employer(ctx, owner)
	if err != nil {
		return nil, err
	}
	rules := p.o.Rules(ctx, owner)
	if rules.Tax != nil && code == rules.Tax.Code {
		s := &taxes.Sheet{Name: code + " " + month, Header: []string{"Name", "Identity card no.", "Month", "Earnings", "Tax", "Paid on"}}
		for _, x := range slips {
			if x.PaidOn[:len(monthLayout)] == month && x.Sheet.TaxCode == code && x.Sheet.Tax > 0 {
				cur := x.Person.Currency
				s.Rows = append(s.Rows, []string{x.Person.Name, x.Person.IDNo, x.Month, taxes.Amount(x.Sheet.Taxable, cur), taxes.Amount(x.Sheet.Tax, cur), x.PaidOn})
			}
		}
		return s, found(s)
	}
	s := &taxes.Sheet{Name: code + " " + month, Header: []string{"Identity card no.", "Last name", "Initials", "Member no.", "Total contribution",
		"Employer's part", "Member's part", "Earnings", "Status (E, N new, V left)", "Zone", "Employer no.", "Month", "Submission no.", "Days worked", "Occupation grade"}}
	for _, x := range slips {
		i := slices.IndexFunc(x.Sheet.Shares, func(y Share) bool { return y.Code == code && y.Employee+y.Employer > 0 })
		if x.Month != month || i < 0 {
			continue
		}
		share, cur := x.Sheet.Shares[i], x.Person.Currency
		last, initials := names(x.Person.Name)
		status := "E"
		switch {
		case strings.HasPrefix(x.Person.End, month):
			status = "V"
		case strings.HasPrefix(x.Person.Start, month):
			status = "N"
		}
		days := "" // payslips from before Sheet.Days
		if x.Sheet.Days > 0 {
			days = quantity(x.Sheet.Days)
		}
		s.Rows = append(s.Rows, []string{x.Person.IDNo, last, initials, x.Person.MemberNo, taxes.Amount(share.Employee+share.Employer, cur), taxes.Amount(share.Employer, cur),
			taxes.Amount(share.Employee, cur), taxes.Amount(x.Sheet.Counted, cur), status, office.Zone, office.Number, strings.ReplaceAll(month, "-", ""), "1",
			days, ""})
	}
	return s, found(s)
}

func found(s *taxes.Sheet) error {
	if len(s.Rows) == 0 {
		return ErrNotFound
	}
	return nil
}

// paid are the paid payslips, by month and name.
func (p *Payroll) paid(ctx context.Context, owner string) ([]Payslip, error) {
	list, err := p.slips(ctx, owner)
	list = slices.DeleteFunc(list, func(x Payslip) bool { return !x.Paid })
	slices.SortFunc(list, func(a, b Payslip) int {
		return cmp.Or(strings.Compare(a.Month, b.Month), strings.Compare(strings.ToLower(a.Person.Name), strings.ToLower(b.Person.Name)), strings.Compare(a.Person.ID, b.Person.ID))
	})
	return list, err
}

// Return is a list a fund wants each half year, or the tax office each year.
type Return struct {
	ID       string // the code and the first month: "ETF:2026-07"
	Code     string
	Name     string
	From, To string // the first and the last month
	By       string // the last day to hand it in
	People   int
	Amount   int64
	Currency string
}

// Returns are the owner's, the newest first. They count what was paid.
func (p *Payroll) Returns(ctx context.Context, owner string) ([]Return, error) {
	slips, err := p.paid(ctx, owner)
	if err != nil {
		return nil, err
	}
	rules := p.o.Rules(ctx, owner)
	all, who := map[string]*Return{}, map[string]bool{}
	add := func(code, name, month, person, cur string, start time.Month, months, after int, n int64) {
		first, last := span(month, start, months)
		id := code + ":" + first.Format(monthLayout)
		if all[id] == nil {
			all[id] = &Return{ID: id, Code: code, Name: name, From: first.Format(monthLayout), To: last.Format(monthLayout),
				By: last.AddDate(0, after+1, -1).Format(dayLayout), Currency: cur}
		}
		all[id].Amount += n
		if k := id + ":" + person; !who[k] {
			who[k] = true
			all[id].People++
		}
	}
	for _, x := range slips {
		for _, c := range rules.Contributions {
			i := slices.IndexFunc(x.Sheet.Shares, func(y Share) bool { return y.Code == c.Code && y.Employee+y.Employer > 0 })
			if c.Half && i >= 0 {
				add(c.Code, c.Name, x.Month, x.Person.ID, x.Person.Currency, time.January, 6, 2, x.Sheet.Shares[i].Employee+x.Sheet.Shares[i].Employer)
			}
		}
		// the tax year has everyone who is taxed, also those too low to pay
		if t := rules.Tax; t != nil && x.Sheet.TaxCode == t.Code {
			add(t.Code, t.Name, x.PaidOn[:len(monthLayout)], x.Person.ID, x.Person.Currency, max(t.YearStart, 1), 12, 1, x.Sheet.Tax)
		}
	}
	out := make([]Return, 0, len(all))
	for _, r := range all {
		out = append(out, *r)
	}
	slices.SortFunc(out, func(a, b Return) int { return cmp.Or(strings.Compare(b.To, a.To), strings.Compare(a.Code, b.Code)) })
	return out, nil
}

// span is the first day of the first and of the last month of the half year
// or year a month is in.
func span(month string, start time.Month, months int) (first, last time.Time) {
	t, _ := time.Parse(monthLayout, month)
	first = t.AddDate(0, -((int(t.Month()-start) + 12) % months), 0)
	return first, first.AddDate(0, months-1, 0)
}

// ReturnSheets are the lists of a Return.
func (p *Payroll) ReturnSheets(ctx context.Context, owner, id string) ([]taxes.Sheet, error) {
	list, err := p.Returns(ctx, owner)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(list, func(r Return) bool { return r.ID == id })
	if i < 0 {
		return nil, ErrNotFound
	}
	r := list[i]
	slips, err := p.paid(ctx, owner)
	if err != nil {
		return nil, err
	}
	rules := p.o.Rules(ctx, owner)
	if rules.Tax != nil && r.Code == rules.Tax.Code {
		return yearSheets(r, slips), nil
	}
	first, _ := time.Parse(monthLayout, r.From)
	s := taxes.Sheet{Name: r.Name + " " + r.From + " to " + r.To, Header: []string{"Member no.", "Name", "Identity card no.", "Total contribution"}}
	for m := range 6 {
		name := first.AddDate(0, m, 0).Format("Jan 2006")
		s.Header = append(s.Header, name+" earnings", name+" contribution")
	}
	type row struct {
		who    Person
		earned [6]int64
		given  [6]int64
	}
	rows := map[string]*row{}
	for _, x := range slips {
		i := slices.IndexFunc(x.Sheet.Shares, func(y Share) bool { return y.Code == r.Code && y.Employee+y.Employer > 0 })
		if i < 0 || x.Month < r.From || x.Month > r.To {
			continue
		}
		if rows[x.Person.ID] == nil {
			rows[x.Person.ID] = &row{}
		}
		at, _ := time.Parse(monthLayout, x.Month)
		m := int(at.Month()-first.Month()+12) % 12
		w := rows[x.Person.ID]
		w.who = x.Person // as they were last
		w.earned[m], w.given[m] = x.Sheet.Counted, x.Sheet.Shares[i].Employee+x.Sheet.Shares[i].Employer
	}
	all := make([]*row, 0, len(rows))
	for _, w := range rows {
		all = append(all, w)
	}
	number := func(p Person) int { n, _ := strconv.Atoi(p.MemberNo); return n }
	slices.SortFunc(all, func(a, b *row) int {
		return cmp.Or(number(a.who)-number(b.who), strings.Compare(a.who.Name, b.who.Name), strings.Compare(a.who.ID, b.who.ID))
	})
	for _, w := range all {
		var sum int64
		var months []string
		for m := range 6 {
			sum += w.given[m]
			months = append(months, taxes.Amount(w.earned[m], r.Currency), taxes.Amount(w.given[m], r.Currency))
		}
		last, initials := names(w.who.Name)
		s.Rows = append(s.Rows, append([]string{w.who.MemberNo, strings.TrimSpace(initials + " " + last), w.who.IDNo, taxes.Amount(sum, r.Currency)}, months...))
	}
	return []taxes.Sheet{s}, nil
}

// yearSheets are the salary tax of a year: who paid it, and who earned too
// little to.
func yearSheets(r Return, slips []Payslip) []taxes.Sheet {
	header := []string{"Name", "Identity card no.", "First month", "Last month", "Payslips", "Earnings", "Tax"}
	with, without := taxes.Sheet{Name: "Tax taken off", Header: header}, taxes.Sheet{Name: "No tax taken off", Header: header}
	type row struct {
		who         Person
		first, last string
		n           int
		earned, tax int64
	}
	rows := map[string]*row{}
	var order []*row
	for _, x := range slips {
		if m := x.PaidOn[:len(monthLayout)]; x.Sheet.TaxCode != r.Code || m < r.From || m > r.To {
			continue
		}
		w := rows[x.Person.ID]
		if w == nil {
			w = &row{first: x.Month}
			rows[x.Person.ID], order = w, append(order, w)
		}
		w.who, w.last, w.n = x.Person, x.Month, w.n+1
		w.earned, w.tax = w.earned+x.Sheet.Taxable, w.tax+x.Sheet.Tax
	}
	slices.SortStableFunc(order, func(a, b *row) int { return strings.Compare(strings.ToLower(a.who.Name), strings.ToLower(b.who.Name)) })
	for _, w := range order {
		s := &without
		if w.tax > 0 {
			s = &with
		}
		s.Rows = append(s.Rows, []string{w.who.Name, w.who.IDNo, w.first, w.last, strconv.Itoa(w.n), taxes.Amount(w.earned, r.Currency), taxes.Amount(w.tax, r.Currency)})
	}
	return []taxes.Sheet{with, without}
}

// Leaving is what somebody gets when they leave.
type Leaving struct {
	Person Person
	// Years are the full ones they have worked, up to today or their last
	// day. Known is false without a first day.
	Years int
	Known bool
	// Entitled says that they have worked long enough, and Since the day
	// that is or was.
	Entitled bool
	Since    string
	// Amount is the gratuity for those years, also before they are
	// entitled: what to put aside.
	Amount int64
	// By is the last day to pay it, when they have left.
	By string
}

// Leavings are what everyone gets, on today's salary. people is how many the
// owner employed at once in the last twelve months, at most. Without
// Rules.Gratuity there are none.
func (p *Payroll) Leavings(ctx context.Context, owner string) (list []Leaving, people int, err error) {
	rules := p.o.Rules(ctx, owner)
	g := rules.Gratuity
	if g == nil {
		return nil, 0, nil
	}
	all, err := p.People(ctx, owner)
	if err != nil {
		return nil, 0, err
	}
	today := p.Today()
	now, _ := time.Parse(dayLayout, today)
	for back := range 13 {
		day, n := now.AddDate(0, -back, 0).Format(dayLayout), 0
		for _, x := range all {
			if (x.Start == "" || x.Start <= day) && (x.End == "" || x.End >= day) {
				n++
			}
		}
		people = max(people, n)
	}
	for _, x := range all {
		if x.Currency != rules.Currency || x.Start > today {
			continue
		}
		l := Leaving{Person: x}
		start, err := time.Parse(dayLayout, x.Start)
		if err != nil {
			list = append(list, l)
			continue
		}
		until := now
		if x.End != "" && x.End < today {
			until, _ = time.Parse(dayLayout, x.End)
			l.By = until.AddDate(0, 0, g.Within).Format(dayLayout)
		}
		l.Known = true
		// the last day counts: a year from 1 Jan is over on 31 Dec
		for !start.AddDate(l.Years+1, 0, -1).After(until) {
			l.Years++
		}
		l.Entitled, l.Since = l.Years >= g.Years, start.AddDate(g.Years, 0, -1).Format(dayLayout)
		each := part(x.Pay, g.Share)
		if x.Per == PerDay {
			each = x.Pay * int64(g.Days)
		}
		l.Amount = each * int64(l.Years)
		list = append(list, l)
	}
	return list, people, nil
}
