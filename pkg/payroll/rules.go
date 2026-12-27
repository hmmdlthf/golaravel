package payroll

import (
	"math"
	"time"
)

// Rules are what the law of a country asks of an employer. The zero value
// asks nothing: a payslip then has only what the employer adds and takes
// off.
type Rules struct {
	// Currency of the amounts in Tax. Rules count only for people paid in it.
	Currency      string
	Contributions []Contribution
	Tax           *Tax
	// Gratuity is what someone gets when they leave. nil: nothing.
	Gratuity *Gratuity
}

// Contribution is a fund the employee, the employer or both pay into every
// month, as a part of the earnings. Rates are in hundredths of a percent
// (800 is 8%).
type Contribution struct {
	Code, Name         string
	Employee, Employer int64
	// DueDay is the day of the next month it must be paid by; 0: its last
	// working day.
	DueDay int
	// Half says the fund wants a list of everyone each half year, by the
	// last day of the second month after it.
	Half bool
}

// Gratuity is paid once, when someone leaves after Years full years: for each
// year, Share hundredths of a percent of a month's salary, or Days days for
// people paid by the day. It is due within Within days. The law asks it of
// employers with People or more.
type Gratuity struct {
	Years, Days, Within, People int
	Share                       int64
}

// Tax is an income tax the employer takes off the salary and pays on.
type Tax struct {
	Code, Name string
	DueDay     int // as in Contribution
	// YearStart is the first month of the tax year (default January). The
	// list of a year is due by the end of the month after it.
	YearStart time.Month
	// Tables by the first month they count for, oldest first. Months before
	// the first have no tax.
	Tables []TaxTable
}

// TaxTable is a monthly tax table: the highest step whose Above is less
// than the earnings counts, as earnings × Rate − Less.
type TaxTable struct {
	From  string // "2025-04"
	Steps []TaxStep
}

// TaxStep is a row of a TaxTable. Rate is in hundredths of a percent.
type TaxStep struct{ Above, Rate, Less int64 }

// SriLanka are the rules of Sri Lanka: EPF (8% and 12%) and ETF (3%, only
// the employer), and APIT by the Inland Revenue's monthly table for people
// with one job. A new table must be added here when the rates change. Bonuses
// paid once a year have an APIT table of their own: type the tax of such a
// payslip (Input.Tax). Gratuity
// is the one of the Payment of Gratuity Act, on the salary alone.
func SriLanka() Rules {
	rs := func(n int64) int64 { return n * 100 }
	return Rules{
		Currency: "LKR",
		Contributions: []Contribution{
			{Code: "EPF", Name: "EPF", Employee: 800, Employer: 1200},
			{Code: "ETF", Name: "ETF", Employer: 300, Half: true},
		},
		Tax: &Tax{Code: "APIT", Name: "APIT (salary tax)", DueDay: 15, YearStart: time.April, Tables: []TaxTable{
			{From: "2025-04", Steps: []TaxStep{
				{Above: rs(150_000), Rate: 600, Less: rs(9_000)},
				{Above: rs(233_333), Rate: 1800, Less: rs(37_000)},
				{Above: rs(275_000), Rate: 2400, Less: rs(53_500)},
				{Above: rs(316_667), Rate: 3000, Less: rs(72_500)},
				{Above: rs(358_333), Rate: 3600, Less: rs(94_000)},
			}},
		}},
		Gratuity: &Gratuity{Years: 5, Share: 5000, Days: 14, Within: 30, People: 15},
	}
}

// Of is the tax on a month's earnings.
func (t *Tax) Of(month string, earnings int64) int64 {
	if t == nil {
		return 0
	}
	var steps []TaxStep
	for _, table := range t.Tables {
		if table.From <= month {
			steps = table.Steps
		}
	}
	var tax int64
	for _, s := range steps {
		if earnings > s.Above {
			tax = max(part(earnings, s.Rate)-s.Less, 0)
		}
	}
	return tax
}

// part is rate hundredths of a percent of n, to the nearest unit.
func part(n, rate int64) int64 { return (n*rate + 5000) / 10000 }

// times multiplies an amount by a number of days or hours, or a share of a
// month.
func times(n int64, by float64) int64 { return int64(math.Round(float64(n) * by)) }

// due is the day of the month after month something must be paid by.
func due(month string, day int) string {
	first, err := time.Parse(monthLayout, month)
	if err != nil {
		return ""
	}
	if day > 0 {
		return first.AddDate(0, 1, day-1).Format(dayLayout)
	}
	d := first.AddDate(0, 2, -1)
	for d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
		d = d.AddDate(0, 0, -1)
	}
	return d.Format(dayLayout)
}
