package customdomain

import "testing"

func TestAreas(t *testing.T) {
	a := Areas{Site: []string{"/", "/shop"}, Admin: []string{"/app", "/billing/"}, Both: []string{"/app/print/invoice", ""}}
	for path, want := range map[string]Serves{
		"/": ServesSite, "": ServesSite, "/shop": ServesSite, "/shop/cart": ServesSite,
		"/app": ServesAdmin, "/app/": ServesAdmin, "/app/api/schema": ServesAdmin, "/app/print/labels/1": ServesAdmin,
		"/billing": ServesAdmin, "/billing/1": ServesAdmin,
		"/app/print/invoice/7": ServesAll, "/app/print/invoices": ServesAdmin,
		"/shopping": ServesAll, "/apple": ServesAll, "/healthz": ServesAll,
	} {
		if got := a.Of(path); got != want {
			t.Errorf("%q is %s, want %s", path, got, want)
		}
	}
}

func TestServes(t *testing.T) {
	for _, tc := range []struct {
		s                Serves
		site, admin, all bool
	}{{"", true, true, true}, {ServesAll, true, true, true}, {ServesSite, true, false, true}, {ServesAdmin, false, true, true}} {
		if tc.s.Opens(ServesSite) != tc.site || tc.s.Opens(ServesAdmin) != tc.admin || tc.s.Opens(ServesAll) != tc.all {
			t.Errorf("%q opens the wrong parts", tc.s)
		}
	}
	for in, want := range map[string]Serves{"": ServesAll, " site ": ServesSite, "ADMIN": ServesAdmin} {
		if got, err := ParseServes(in); err != nil || got != want {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}
	if _, err := ParseServes("shop"); err == nil {
		t.Error("an unknown value was accepted")
	}
}
