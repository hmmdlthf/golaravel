// Package seo writes what search engines, browser tabs and messaging apps
// read from a page's <head>: its title, description, icon and link preview.
//
// Page.HTML gives the tags for a page you build yourself. Apply puts them in
// a finished document and replaces the ones it had, for pages whose markup
// isn't yours to change: a customer's theme, or a Flutter build's index.html.
package seo

import (
	"bytes"
	"html"
	"net/url"
	"strconv"
	"strings"

	xhtml "golang.org/x/net/html"
)

// Page is what a page says about itself. Empty fields write nothing.
type Page struct {
	// Title is the browser tab's and the search result's title. ShareTitle
	// is the link preview's (default Title).
	Title      string
	ShareTitle string
	// Description is one or two sentences for search results and previews.
	Description string
	// URL is the page's canonical, absolute address.
	URL string
	// Type is the Open Graph type ("website", "product"); default "website"
	// when there is anything to preview.
	Type string
	// SiteName is the site the page belongs to.
	SiteName string
	// Image is the link preview's picture, an absolute URL (Absolute makes
	// one). Messaging apps want a JPEG or PNG of 1200 × 630 pixels:
	// ShareImage makes it. Width and Height are optional.
	Image                   string
	ImageWidth, ImageHeight int
	ImageAlt                string
	// Icon is the favicon and TouchIcon the home screen icon of iOS.
	Icon      string
	TouchIcon string
	// Robots is the robots tag ("noindex, nofollow").
	Robots string
	// ThemeColor colours the browser's own bars on phones.
	ThemeColor string
	// Verify are the codes that prove a site's owner to other services.
	Verify Verification
}

// Verification are ownership codes, as each service's "meta tag" method
// gives them. Code reads one from a whole pasted tag.
type Verification struct {
	Google    string // Google Search Console
	Bing      string // Bing Webmaster Tools
	Facebook  string // Meta Business (domain verification)
	Pinterest string
}

// tag is one element of the head, and what it replaces there.
type tag struct {
	element string // "title", "meta" or "link"
	attr    string // "name", "property" or "rel"
	key     string
	value   string
}

func (t tag) html() string {
	switch t.element {
	case "title":
		return "<title>" + html.EscapeString(t.value) + "</title>"
	case "link":
		return `<link rel="` + t.key + `" href="` + html.EscapeString(t.value) + `">`
	}
	return `<meta ` + t.attr + `="` + t.key + `" content="` + html.EscapeString(t.value) + `">`
}

func (p Page) tags() []tag {
	var out []tag
	add := func(element, attr, key, value string) {
		if value = strings.Join(strings.Fields(value), " "); value != "" {
			out = append(out, tag{element, attr, key, value})
		}
	}
	share := p.ShareTitle
	if share == "" {
		share = p.Title
	}
	typ := p.Type
	if typ == "" && (share != "" || p.Image != "") {
		typ = "website"
	}
	add("title", "", "title", p.Title)
	add("meta", "name", "description", p.Description)
	add("link", "rel", "canonical", p.URL)
	add("meta", "name", "robots", p.Robots)
	add("meta", "property", "og:type", typ)
	add("meta", "property", "og:site_name", p.SiteName)
	add("meta", "property", "og:title", share)
	add("meta", "property", "og:description", p.Description)
	add("meta", "property", "og:url", p.URL)
	if p.Image != "" {
		add("meta", "property", "og:image", p.Image)
		if p.ImageWidth > 0 && p.ImageHeight > 0 {
			add("meta", "property", "og:image:width", strconv.Itoa(p.ImageWidth))
			add("meta", "property", "og:image:height", strconv.Itoa(p.ImageHeight))
		}
		add("meta", "property", "og:image:alt", p.ImageAlt)
		add("meta", "name", "twitter:card", "summary_large_image")
	}
	add("link", "rel", "icon", p.Icon)
	add("link", "rel", "apple-touch-icon", p.TouchIcon)
	add("meta", "name", "theme-color", p.ThemeColor)
	add("meta", "name", "google-site-verification", p.Verify.Google)
	add("meta", "name", "msvalidate.01", p.Verify.Bing)
	add("meta", "name", "facebook-domain-verification", p.Verify.Facebook)
	add("meta", "name", "p:domain_verify", p.Verify.Pinterest)
	return out
}

// HTML is the page's tags, one on each line.
func (p Page) HTML() string {
	var b strings.Builder
	for _, t := range p.tags() {
		b.WriteString(t.html())
		b.WriteByte('\n')
	}
	return b.String()
}

// replaces lists the tags a page's own make obsolete, by "element key".
func replaces(tags []tag) map[string]bool {
	out := map[string]bool{}
	for _, t := range tags {
		out[t.element+" "+t.key] = true
		switch t.key {
		case "icon":
			out["link shortcut icon"] = true
		case "og:image":
			// what the old picture said about itself goes with it
			for _, k := range []string{"og:image:url", "og:image:secure_url", "og:image:type", "og:image:width",
				"og:image:height", "og:image:alt", "twitter:image", "twitter:image:alt"} {
				out["meta "+k] = true
			}
		case "og:title":
			out["meta twitter:title"] = true
		case "og:description":
			out["meta twitter:description"] = true
		}
	}
	return out
}

// Apply puts the page's tags in an HTML document's <head>, in place of the
// ones it has for the same things, and leaves the rest as it is. A document
// without a <head> is returned unchanged.
func Apply(doc []byte, p Page) []byte {
	tags := p.tags()
	if len(tags) == 0 {
		return doc
	}
	drop := replaces(tags)

	var head bytes.Buffer
	insert := -1 // where the tags go in head: after <head>, or its charset
	z := xhtml.NewTokenizer(bytes.NewReader(doc))
	read := 0
	for {
		tt := z.Next()
		if tt == xhtml.ErrorToken {
			return doc // no complete head
		}
		raw := z.Raw()
		read += len(raw)
		kind := ""
		var key string
		charset := false
		switch tt {
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			// z.TagName lower-cases raw in place: copy first
			raw = bytes.Clone(raw)
			name, more := z.TagName()
			kind = string(name)
			for more && (kind == "meta" || kind == "link") {
				var k, v []byte
				k, v, more = z.TagAttr()
				switch string(k) {
				case "name", "property", "rel":
					key = strings.ToLower(strings.TrimSpace(string(v)))
				case "charset":
					charset = true
				}
			}
			if kind == "title" {
				key = "title"
			}
		case xhtml.EndTagToken:
			name, _ := z.TagName()
			if string(name) == "head" && insert >= 0 {
				var out bytes.Buffer
				out.Grow(len(doc) + 1024)
				out.Write(head.Bytes()[:insert])
				out.WriteByte('\n')
				for _, t := range tags {
					out.WriteString("  " + t.html() + "\n")
				}
				out.Write(bytes.TrimPrefix(head.Bytes()[insert:], []byte("\n")))
				out.Write(doc[read-len(raw):])
				return out.Bytes()
			}
		}
		if insert >= 0 && key != "" && drop[kind+" "+key] {
			if kind == "title" && tt == xhtml.StartTagToken {
				for { // its text and end tag
					tt = z.Next()
					if tt == xhtml.ErrorToken {
						return doc
					}
					read += len(z.Raw())
					if tt == xhtml.EndTagToken {
						break
					}
				}
			}
			continue
		}
		head.Write(raw)
		if kind == "head" && insert < 0 || charset && insert >= 0 {
			insert = head.Len()
		}
	}
}

// Code is a verification code from what people paste: the code itself, or
// the whole <meta … content="code"> tag the service shows.
func Code(pasted string) string {
	pasted = strings.TrimSpace(pasted)
	if !strings.HasPrefix(pasted, "<") {
		return pasted
	}
	z := xhtml.NewTokenizer(strings.NewReader(pasted))
	for {
		switch z.Next() {
		case xhtml.ErrorToken:
			return ""
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			for _, a := range z.Token().Attr {
				if a.Key == "content" {
					return strings.TrimSpace(a.Val)
				}
			}
		}
	}
}

// Absolute makes a link on the site at base ("https://shop.example")
// absolute, as link previews need it. Links with a scheme stay as they are.
func Absolute(base, link string) string {
	link = strings.TrimSpace(link)
	if link == "" {
		return ""
	}
	b, err := url.Parse(base)
	if err != nil {
		return link
	}
	u, err := b.Parse(link)
	if err != nil {
		return link
	}
	return u.String()
}
