package payroll

import (
	"errors"
	"reflect"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/books"
)

func TestNames(t *testing.T) {
	for in, want := range map[string][2]string{"Nimal Kumara Perera": {"PERERA", "NK"}, "A.B. Perera": {"PERERA", "AB"}, "Perera, A.B.": {"PERERA", "AB"}, "Nimal": {"NIMAL", ""}, " ": {}} {
		if a, b := names(in); a != want[0] || b != want[1] {
			t.Errorf("%q: %q %q", in, a, b)
		}
	}
}

func TestPapers(t *testing.T) {
	w := newWorld(t, &MemoryStore{})
	ctx := w.ctx
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	nimal, err := w.SavePerson(ctx, "org", Person{Name: "Nimal Kumara Perera", IDNo: "199012345678", MemberNo: "10", Currency: "LKR", Pay: rs(200_000), Contributions: true, Taxed: true, Start: "2020-01-01"})
	must(err)
	sita, err := w.SavePerson(ctx, "org", Person{Name: "Sita Silva", MemberNo: "9", Currency: "LKR", Pay: rs(62_000), Contributions: true, Taxed: true, Start: "2026-12-17"})
	must(err)
	_, err = w.SavePerson(ctx, "org", Person{Name: "Helper", Currency: "LKR", Per: PerDay, Pay: rs(3_000), Start: "2021-12-28"})
	must(err)
	_, err = w.SavePerson(ctx, "org", Person{Name: "Unknown", Currency: "LKR", Pay: rs(3_000)})
	must(err)
	_, err = w.SavePerson(ctx, "org", Person{Name: "Abroad", Currency: "USD", Pay: 100, Start: "2010-01-01"})
	must(err)
	if err := w.SaveEmployer(ctx, "org", Employer{Number: "12a"}); field(err) != "number" {
		t.Error(err)
	}
	must(w.SaveEmployer(ctx, "org", Employer{Zone: "a", Number: "12345"}))
	must(w.SaveEmployer(ctx, "org", Employer{Zone: "b", Number: "12345"}))

	_, err = w.MakePayslips(ctx, "org", "2026-12")
	must(err)
	if _, err := w.DueSheet(ctx, "org", "2026-12:EPF"); !errors.Is(err, ErrNotFound) {
		t.Error("a list of drafts:", err)
	}
	for _, x := range []*Person{nimal, sita} {
		_, err = w.Pay(ctx, "org", slipID("2026-12", x.ID), Payment{Money: books.Bank})
		must(err)
	}
	dues, err := w.Dues(ctx, "org")
	must(err)
	for _, d := range dues { // every due has a list
		s, err := w.DueSheet(ctx, "org", d.ID())
		must(err)
		if len(s.Rows[0]) != len(s.Header) {
			t.Errorf("%s: %v", d.ID(), s.Rows)
		}
	}
	epf, _ := w.DueSheet(ctx, "org", "2026-12:EPF")
	if want := [][]string{
		{"199012345678", "PERERA", "NK", "10", "40000.00", "24000.00", "16000.00", "200000.00", "E", "B", "12345", "202612", "1", "31", ""},
		{"", "SILVA", "S", "9", "6000.00", "3600.00", "2400.00", "30000.00", "N", "B", "12345", "202612", "1", "15", ""}}; !reflect.DeepEqual(epf.Rows, want) {
		t.Errorf("EPF: %v", epf.Rows)
	}
	if s, _ := w.DueSheet(ctx, "org", "2027-01:APIT"); len(s.Rows) != 1 || s.Rows[0][4] != "3000.00" {
		t.Errorf("tax: %v", s.Rows)
	}
	if _, err := w.DueSheet(ctx, "other", "2026-12:EPF"); !errors.Is(err, ErrNotFound) {
		t.Error("another owner's list:", err)
	}

	list, err := w.Returns(ctx, "org")
	must(err)
	if len(list) != 2 || list[0].ID != "APIT:2026-04" || list[0].By != "2027-04-30" || list[0].People != 2 || list[0].Amount != rs(3_000) ||
		list[1].ID != "ETF:2026-07" || list[1].By != "2027-02-28" || list[1].Amount != rs(6_900) {
		t.Fatalf("%+v", list)
	}
	half, err := w.ReturnSheets(ctx, "org", "ETF:2026-07")
	must(err)
	if r := half[0].Rows; len(r) != 2 || r[0][0] != "9" || r[1][1] != "NK PERERA" || r[1][3] != "6000.00" || r[1][14] != "200000.00" || r[1][15] != "6000.00" || r[1][4] != "0.00" || len(r[0]) != len(half[0].Header) {
		t.Errorf("ETF: %v", r)
	}
	year, err := w.ReturnSheets(ctx, "org", "APIT:2026-04")
	must(err)
	if len(year) != 2 || len(year[0].Rows) != 1 || year[0].Rows[0][6] != "3000.00" || len(year[1].Rows) != 1 || year[1].Rows[0][0] != "Sita Silva" {
		t.Errorf("year: %+v", year)
	}
	if _, err := w.ReturnSheets(ctx, "org", "ETF:2026-01"); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}

	leave, people, err := w.Leavings(ctx, "org")
	must(err)
	got := map[string]Leaving{}
	for _, l := range leave {
		got[l.Person.Name] = l
	}
	if people != 5 || len(got) != 4 || got["Unknown"].Known {
		t.Errorf("%d people, %+v", people, got)
	}
	// seven years on 31 December 2026, half a salary for each
	if l := got["Nimal Kumara Perera"]; l.Years != 7 || !l.Entitled || l.Amount != rs(700_000) || l.Since != "2024-12-31" {
		t.Errorf("%+v", l)
	}
	if l := got["Helper"]; l.Years != 5 || !l.Entitled || l.Amount != rs(14*3_000*5) {
		t.Errorf("%+v", l)
	}
	if l := got["Sita Silva"]; l.Years != 0 || l.Entitled || l.Amount != 0 || l.Since != "2031-12-16" {
		t.Errorf("%+v", l)
	}
	nimal.End = "2026-12-30"
	_, err = w.SavePerson(ctx, "org", *nimal)
	must(err)
	leave, _, _ = w.Leavings(ctx, "org")
	for _, l := range leave {
		if l.Person.ID == nimal.ID && (l.Years != 6 || l.By != "2027-01-29") {
			t.Errorf("left: %+v", l)
		}
	}
}
