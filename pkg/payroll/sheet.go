package payroll

import (
	"strconv"
	"time"
)

// ItemKind says how something added to or taken off a salary counts.
type ItemKind string

const (
	// Allowance is part of the salary: contributions and tax are counted on
	// it. Commissions are allowances too.
	Allowance ItemKind = "allowance"
	// Extra is taxed, but no contributions are counted on it: overtime, a
	// bonus.
	Extra ItemKind = "extra"
	// Refund gives back what the person spent: neither counts on it.
	Refund ItemKind = "refund"
	// Deduction is taken off what is paid out.
	Deduction ItemKind = "deduction"

	kindPay     ItemKind = "pay"
	kindAdvance ItemKind = "advance"
)

func (k ItemKind) valid() bool {
	return k == Allowance || k == Extra || k == Refund || k == Deduction
}

// Item is something added to or taken off a salary.
type Item struct {
	Name   string   `json:"name"`
	Kind   ItemKind `json:"kind"`
	Amount int64    `json:"amount"`
}

// Line is a line of a payslip. Amount is below zero for what is taken off.
type Line struct {
	Item
	// AdvanceID is the advance a line pays back.
	AdvanceID string `json:"advance_id,omitempty"`
	// Earned are the earnings a line pays, by Earning.Key.
	Earned map[string]int64 `json:"earned,omitempty"`
}

// Share is what a contribution takes on one payslip.
type Share struct {
	Code     string `json:"code"`
	Name     string `json:"name"`
	Rate     int64  `json:"rate,omitempty"`          // of the employee
	EmpRate  int64  `json:"employer_rate,omitempty"` // of the employer
	Employee int64  `json:"employee,omitempty"`
	Employer int64  `json:"employer,omitempty"`
}

// Sheet is a payslip worked out.
type Sheet struct {
	// Days are the days it pays for, also of people paid by the month.
	Days float64 `json:"days,omitempty"`
	// Lines are the salary and what was added, then what was taken off.
	// Contributions and tax are not among them.
	Lines []Line `json:"lines"`
	// Gross is everything earned; Counted is the part contributions are
	// counted on and Taxable the part tax is.
	Gross   int64   `json:"gross"`
	Counted int64   `json:"counted"`
	Taxable int64   `json:"taxable"`
	Shares  []Share `json:"shares,omitempty"`
	Tax     int64   `json:"tax,omitempty"`
	TaxName string  `json:"tax_name,omitempty"`
	TaxCode string  `json:"tax_code,omitempty"`
	// Advances is what is paid back of advances, and Taken the other
	// deductions.
	Advances int64 `json:"advances,omitempty"`
	Taken    int64 `json:"taken,omitempty"`
	// Net is what the person gets, Cost what they cost the employer.
	Net  int64 `json:"net"`
	Cost int64 `json:"cost"`
}

// Input is what the employer fills in on one payslip.
type Input struct {
	// Days worked, for people paid by the day.
	Days float64 `json:"days,omitempty"`
	// UnpaidDays are taken off a monthly salary, each as one day of that
	// month.
	UnpaidDays float64 `json:"unpaid_days,omitempty"`
	// Hours of overtime, at Person.HourRate.
	Hours float64 `json:"hours,omitempty"`
	Items []Item  `json:"items,omitempty"`
	// Tax replaces the tax worked out by the rules.
	Tax *int64 `json:"tax,omitempty"`
	// KeepAdvances takes nothing back of advances this month.
	KeepAdvances bool   `json:"keep_advances,omitempty"`
	Note         string `json:"note,omitempty"`

	earned []Line  // see Options.Earned
	away   float64 // see Options.Unpaid
}

func quantity(n float64) string { return strconv.FormatFloat(n, 'f', -1, 64) }

// Calculate works out a payslip. advances are the person's, with what is
// left of each.
func Calculate(p Person, month string, in Input, r Rules, advances []Advance) (Sheet, error) {
	var s Sheet
	first, err := time.Parse(monthLayout, month)
	if err != nil {
		return s, invalid("month", "choose a month")
	}
	add := func(kind ItemKind, name string, amount int64) {
		if amount != 0 {
			s.Lines = append(s.Lines, Line{Item: Item{Name: name, Kind: kind, Amount: amount}})
		}
	}
	if in.Days < 0 || in.UnpaidDays < 0 || in.Hours < 0 {
		return s, invalid("days", "days and hours can't be below zero")
	}
	inMonth := float64(first.AddDate(0, 1, -1).Day())
	worked := p.daysIn(first)
	switch p.Per {
	case PerDay:
		s.Days = in.Days
		if in.Days > inMonth {
			return s, invalid("days", "this month has "+quantity(inMonth)+" days")
		}
		add(kindPay, "Pay, "+quantity(in.Days)+" days", times(p.Pay, in.Days))
	default:
		unpaid := in.UnpaidDays + min(in.away, max(worked-in.UnpaidDays, 0))
		if in.UnpaidDays > worked {
			return s, invalid("unpaid_days", "they worked "+quantity(worked)+" days this month")
		}
		s.Days = max(worked-unpaid, 0)
		name := "Salary"
		if worked < inMonth {
			name = "Salary, " + quantity(worked) + " of " + quantity(inMonth) + " days"
		}
		full := times(p.Pay, worked/inMonth)
		add(kindPay, name, full)
		// off what is left of the salary, so that a month without a day
		// worked comes to nothing
		add(kindPay, "Unpaid leave, "+quantity(unpaid)+" days", -min(times(p.Pay, unpaid/inMonth), full))
	}
	if in.Hours > 0 && p.HourRate == 0 {
		return s, invalid("hours", "first say what "+p.Name+" gets for an hour of overtime")
	}
	add(Extra, "Overtime, "+quantity(in.Hours)+" hours", times(p.HourRate, in.Hours))
	items := append(append([]Item(nil), p.Items...), in.Items...)
	for _, it := range items {
		if it.Kind != Deduction {
			add(it.Kind, it.Name, it.Amount)
		}
	}
	s.Lines = append(s.Lines, in.earned...)
	for _, l := range s.Lines {
		s.Gross += l.Amount
		if l.Kind != Refund {
			s.Taxable += l.Amount
			if l.Kind != Extra {
				s.Counted += l.Amount
			}
		}
	}
	s.Net, s.Cost = s.Gross, s.Gross
	if p.Currency == r.Currency && r.Currency != "" {
		if p.Contributions {
			for _, c := range r.Contributions {
				sh := Share{Code: c.Code, Name: c.Name, Rate: c.Employee, EmpRate: c.Employer,
					Employee: part(s.Counted, c.Employee), Employer: part(s.Counted, c.Employer)}
				s.Shares = append(s.Shares, sh)
				s.Net -= sh.Employee
				s.Cost += sh.Employer
			}
		}
		if r.Tax != nil {
			s.TaxName, s.TaxCode = r.Tax.Name, r.Tax.Code
			if p.Taxed {
				s.Tax = r.Tax.Of(month, s.Taxable)
			}
			if in.Tax != nil {
				if s.Tax = *in.Tax; s.Tax < 0 {
					return s, invalid("tax", "the tax can't be below zero")
				}
			}
			s.Net -= s.Tax
		}
	}
	for _, it := range items {
		if it.Kind == Deduction {
			add(Deduction, it.Name, -it.Amount)
			s.Taken += it.Amount
		}
	}
	if s.Net -= s.Taken; s.Net < 0 {
		return s, invalid("items", "more is taken off than "+p.Name+" earns this month")
	}
	s.Cost -= s.Taken
	if in.KeepAdvances {
		return s, nil
	}
	for _, a := range advances {
		back := a.Left
		if a.Monthly > 0 {
			back = min(back, a.Monthly)
		}
		if back = min(back, s.Net); back <= 0 || a.PersonID != p.ID || a.Date > first.AddDate(0, 1, -1).Format(dayLayout) {
			continue
		}
		s.Lines = append(s.Lines, Line{Item: Item{Name: "Advance of " + a.Date, Kind: kindAdvance, Amount: -back}, AdvanceID: a.ID})
		s.Advances += back
		s.Net -= back
	}
	return s, nil
}
