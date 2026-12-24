package customdomain

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
)

type fakeDNS struct {
	txt   map[string][]string
	cname map[string]string
	host  map[string][]string
	err   error
}

func (f fakeDNS) miss(name string) error {
	if f.err != nil {
		return f.err
	}
	return &net.DNSError{Name: name, IsNotFound: true}
}

func (f fakeDNS) LookupTXT(_ context.Context, n string) ([]string, error) {
	if v, ok := f.txt[n]; ok {
		return v, nil
	}
	return nil, f.miss(n)
}

func (f fakeDNS) LookupCNAME(_ context.Context, n string) (string, error) {
	if v, ok := f.cname[n]; ok {
		return v, nil
	}
	return "", f.miss(n)
}

func (f fakeDNS) LookupHost(_ context.Context, n string) ([]string, error) {
	if v, ok := f.host[n]; ok {
		return v, nil
	}
	return nil, f.miss(n)
}

func TestRecords(t *testing.T) {
	c := Config{Target: "App.Example.com.", Prefix: "_shop", Resolver: fakeDNS{host: map[string][]string{"app.example.com": {"2001:db8::1", "192.0.2.1", "192.0.2.1"}}}}
	line := func(rs []Record) string {
		var out []string
		for _, r := range rs {
			out = append(out, r.Type+" "+r.Name+" "+r.Host+" "+r.Value)
		}
		return strings.Join(out, "\n")
	}
	for domain, want := range map[string]string{
		"pos.freshmart.lk":     "TXT _shop.pos.freshmart.lk _shop.pos tok\nCNAME pos.freshmart.lk pos app.example.com",
		"a.b.freshmart.com.lk": "TXT _shop.a.b.freshmart.com.lk _shop.a.b tok\nCNAME a.b.freshmart.com.lk a.b app.example.com",
		"freshmart.com.lk":     "TXT _shop.freshmart.com.lk _shop tok\nA freshmart.com.lk @ 192.0.2.1\nAAAA freshmart.com.lk @ 2001:db8::1",
	} {
		if got := line(c.Records(t.Context(), domain, "tok")); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", domain, got, want)
		}
	}
	// the target can't be looked up: the CNAME is better than nothing
	c.Resolver = fakeDNS{}
	if got := line(c.Records(t.Context(), "freshmart.lk", "tok")); !strings.Contains(got, "CNAME freshmart.lk @ app.example.com") {
		t.Errorf("fallback: %s", got)
	}
}

func TestCheck(t *testing.T) {
	txt := map[string][]string{DefaultPrefix + ".pos.shop.lk": {"other", " tok "}, DefaultPrefix + ".shop.lk": {"tok"}}
	hosts := func(domain, ip string) map[string][]string {
		return map[string][]string{"app.example.com": {"192.0.2.1"}, domain: {ip}}
	}
	for name, tc := range map[string]struct {
		dns    fakeDNS
		domain string
		want   string // "" or part of the problem
	}{
		"cname":             {fakeDNS{txt: txt, cname: map[string]string{"pos.shop.lk": "App.example.com."}}, "pos.shop.lk", ""},
		"same addresses":    {fakeDNS{txt: txt, host: hosts("shop.lk", "192.0.2.1")}, "shop.lk", ""},
		"no txt":            {fakeDNS{}, "pos.shop.lk", "TXT record _golaravel-verify.pos.shop.lk with value tok was not found"},
		"dns down":          {fakeDNS{err: errors.New("timeout")}, "pos.shop.lk", "Could not read DNS"},
		"not pointed":       {fakeDNS{txt: txt, host: map[string][]string{"app.example.com": {"192.0.2.1"}}}, "pos.shop.lk", "does not resolve yet. Add a CNAME record pointing to app.example.com"},
		"elsewhere":         {fakeDNS{txt: txt, host: hosts("pos.shop.lk", "203.0.113.9")}, "pos.shop.lk", "points somewhere else"},
		"apex elsewhere":    {fakeDNS{txt: txt, host: hosts("shop.lk", "203.0.113.9")}, "shop.lk", "an A record pointing to 192.0.2.1"},
		"target unresolved": {fakeDNS{txt: txt}, "pos.shop.lk", "Could not resolve app.example.com"},
	} {
		got := Config{Target: "app.example.com", Resolver: tc.dns}.Check(t.Context(), tc.domain, "tok")
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
	// an empty token never proves anything
	empty := fakeDNS{txt: map[string][]string{DefaultPrefix + ".pos.shop.lk": {""}}}
	if (Config{Target: "app.example.com", Resolver: empty}).CheckOwner(t.Context(), "pos.shop.lk", "") == "" {
		t.Error("an empty token was accepted")
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		" https://POS.Shop.lk/admin ": "pos.shop.lk", "shop.lk.": "shop.lk", "bücher.example": "xn--bcher-kva.example",
	} {
		if got, err := Normalize(in, "app.example.com"); err != nil || got != want {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "shop", "1.2.3.4", "a_b.shop.lk", "-a.shop.lk", "x.app.example.com", "app.example.com", "a.localhost", "a..lk"} {
		_, err := Normalize(in, "App.example.com")
		var inv Invalid
		if !errors.As(err, &inv) || inv.StatusCode() != 422 {
			t.Errorf("%q was accepted (%v)", in, err)
		}
	}
}
