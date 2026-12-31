// Package customdomain lets customers of a multi-tenant app use a domain they
// own: it cleans up what they type, says which DNS records to create, and
// checks that those records are in place.
//
// Two things are proven with DNS: a TXT record holding a token shows that the
// customer owns the domain, and a CNAME (or, for a domain without a
// subdomain, address records) sends its visitors to the app. Areas and Serves
// let a customer choose what each domain opens, such as the website on one and
// the admin panel on another. Storing domains, tokens and states is up to the
// app.
package customdomain

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

// DefaultPrefix is the first label of the TXT record's name when
// Config.Prefix is empty.
const DefaultPrefix = "_golaravel-verify"

// Resolver is the part of net.Resolver used here (replaceable in tests).
type Resolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
	LookupCNAME(ctx context.Context, host string) (string, error)
	LookupHost(ctx context.Context, host string) ([]string, error)
}

// Config describes the app's side of a custom domain.
type Config struct {
	// Target is the host customers point their domain at, e.g. "app.example.com".
	Target string
	// Prefix is the first label of the TXT record's name; default DefaultPrefix.
	Prefix string
	// Resolver overrides the system's DNS resolver.
	Resolver Resolver
}

// Invalid is an error about a domain, worded for the user.
type Invalid string

func (e Invalid) Error() string { return string(e) }

// StatusCode lets HTTP handlers and admin panels answer 422 with the message.
func (e Invalid) StatusCode() int { return 422 }

// Record is one DNS record the customer creates.
type Record struct {
	// Type is "TXT", "CNAME", "A" or "AAAA".
	Type string `json:"type"`
	// Name is the full name, e.g. "_golaravel-verify.shop.example.com".
	Name string `json:"name"`
	// Host is Name as most DNS providers want it typed: without the zone
	// ("_golaravel-verify.shop"), or "@" for the zone itself.
	Host  string `json:"host"`
	Value string `json:"value"`
	// Purpose says in a few words what the record is for.
	Purpose string `json:"purpose"`
}

// Zone is the part of domain that is bought from a registrar and managed at a
// DNS provider: "example.com" for "shop.example.com", "example.com.lk" for
// "shop.example.com.lk". It is domain itself when that can't be told.
func Zone(domain string) string {
	zone, err := publicsuffix.EffectiveTLDPlusOne(domain)
	if err != nil {
		return domain
	}
	return zone
}

// IsApex reports whether domain has no subdomain. DNS allows no CNAME there.
func IsApex(domain string) bool { return Zone(domain) == domain }

// Host is a record name as typed at the DNS provider of zone: "@" for the
// zone itself, else the name without the zone.
func Host(name, zone string) string {
	if name == zone {
		return "@"
	}
	return strings.TrimSuffix(name, "."+zone)
}

func (c Config) resolver() Resolver {
	if c.Resolver != nil {
		return c.Resolver
	}
	return net.DefaultResolver
}

func (c Config) target() string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(c.Target), "."))
}

// TXTName is the name of the TXT record that proves domain's ownership.
func (c Config) TXTName(domain string) string {
	if c.Prefix == "" {
		return DefaultPrefix + "." + domain
	}
	return c.Prefix + "." + domain
}

// Records are the DNS records to create for domain, with token the value that
// proves its ownership. A domain without a subdomain gets the target's
// addresses instead of a CNAME, looked up now (for at most 3 seconds); when
// that fails the CNAME is given, which many providers accept as an ALIAS or
// flattened record.
func (c Config) Records(ctx context.Context, domain, token string) []Record {
	zone := Zone(domain)
	out := []Record{{Type: "TXT", Name: c.TXTName(domain), Host: Host(c.TXTName(domain), zone), Value: token, Purpose: "Proves the domain is yours"}}
	point := Record{Type: "CNAME", Name: domain, Host: Host(domain, zone), Value: c.target(), Purpose: "Sends visitors here"}
	if domain != zone {
		return append(out, point)
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	found, _ := c.resolver().LookupHost(ctx, c.target())
	var v4, v6 []Record
	slices.Sort(found)
	for _, a := range slices.Compact(found) {
		ip, err := netip.ParseAddr(a)
		if err != nil {
			continue
		}
		r := point
		r.Value = a
		if ip.Unmap().Is4() {
			r.Type = "A"
			v4 = append(v4, r)
		} else {
			r.Type = "AAAA"
			v6 = append(v6, r)
		}
	}
	if len(v4)+len(v6) == 0 {
		return append(out, point)
	}
	return append(append(out, v4...), v6...)
}

// Check looks the records up. It returns "" when the token is in the TXT
// record and the domain leads to the target, else what is wrong, worded for
// the customer.
func (c Config) Check(ctx context.Context, domain, token string) string {
	if problem := c.CheckOwner(ctx, domain, token); problem != "" {
		return problem
	}
	return c.CheckTarget(ctx, domain)
}

// CheckOwner is the TXT half of Check.
func (c Config) CheckOwner(ctx context.Context, domain, token string) string {
	name := c.TXTName(domain)
	txts, err := c.resolver().LookupTXT(ctx, name)
	if err != nil && !isNotFound(err) {
		return "Could not read DNS for " + domain + ". Try again in a few minutes."
	}
	for _, t := range txts {
		if token != "" && strings.TrimSpace(t) == token {
			return ""
		}
	}
	return fmt.Sprintf("TXT record %s with value %s was not found yet. DNS changes can take up to an hour.", name, token)
}

// CheckTarget is the routing half of Check: a CNAME to the target, or the
// same addresses (address records, ALIAS or a flattened CNAME).
func (c Config) CheckTarget(ctx context.Context, domain string) string {
	r, target := c.resolver(), c.target()
	if cname, err := r.LookupCNAME(ctx, domain); err == nil && strings.TrimSuffix(strings.ToLower(cname), ".") == target {
		return ""
	}
	want, err := r.LookupHost(ctx, target)
	if err != nil {
		return "Could not resolve " + target + ". Try again in a few minutes."
	}
	record := "a CNAME record pointing to " + target
	if IsApex(domain) {
		record = "an A record pointing to " + strings.Join(want, " or ")
	}
	got, err := r.LookupHost(ctx, domain)
	if err != nil || len(got) == 0 {
		return fmt.Sprintf("%s does not resolve yet. Add %s.", domain, record)
	}
	for _, a := range got {
		if slices.Contains(want, a) {
			return ""
		}
	}
	return fmt.Sprintf("%s points somewhere else. Replace its records with %s.", domain, record)
}

func isNotFound(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) && dnsErr.IsNotFound
}

// Normalize returns a domain typed by a user in its canonical form (lower
// case, ASCII, without scheme or path), or an Invalid error. Domains in or
// under one of reserved, the app's own, are refused.
func Normalize(raw string, reserved ...string) (string, error) {
	d := strings.TrimSpace(strings.ToLower(raw))
	d = strings.TrimPrefix(strings.TrimPrefix(d, "https://"), "http://")
	d = strings.TrimSuffix(strings.SplitN(d, "/", 2)[0], ".")
	if d == "" {
		return "", Invalid("Enter a domain, for example shop.example.com.")
	}
	d, err := idna.Lookup.ToASCII(d)
	if err != nil {
		return "", Invalid("This is not a valid domain name.")
	}
	if _, err := netip.ParseAddr(d); err == nil {
		return "", Invalid("Use a domain name, not an IP address.")
	}
	labels := strings.Split(d, ".")
	if len(d) > 253 || len(labels) < 2 {
		return "", Invalid("Enter a full domain, for example shop.example.com.")
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || strings.HasPrefix(l, "-") || strings.HasSuffix(l, "-") {
			return "", Invalid("This is not a valid domain name.")
		}
		for _, r := range l {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
				return "", Invalid("This is not a valid domain name.")
			}
		}
	}
	for _, base := range reserved {
		base = strings.ToLower(base)
		if base != "" && (d == base || strings.HasSuffix(d, "."+base)) {
			return "", Invalid("Addresses on " + base + " are managed for you. Add a domain you own.")
		}
	}
	if strings.HasSuffix(d, ".localhost") {
		return "", Invalid("This is not a public domain.")
	}
	return d, nil
}
