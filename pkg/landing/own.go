package landing

import (
	"cmp"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// MaxOwn is how long the HTML of an own page may be, in bytes.
const MaxOwn = 600 << 10

// Own is a page made elsewhere, such as by an AI, that passed Check.
//
// Its author writes the words and the look. What must be right is put in when
// it is shown, where the author wrote a mark such as {{form}} or {{phone}}.
// It is written out again from a list of what is allowed, and the browser is
// told to run no programs and load nothing from elsewhere.
type Own struct {
	// Title and Text are its <title> and description, Lang the language it
	// says it is in ("" when it doesn't say).
	Title, Text, Lang string

	styles []styleTag
	body   *html.Node
}

type styleTag struct{ media, css string }

// Rules are what a page may use.
type Rules struct {
	// Pictures are the names {{picture:<name>}} may have.
	Pictures []string
	// Hosts are the other websites links may lead to, with their
	// subdomains (SocialHosts when nil). A host may end in a path:
	// "google.com/maps".
	Hosts []string
}

// SocialHosts are where businesses have pages of their own.
var SocialHosts = []string{"facebook.com", "fb.com", "fb.me", "instagram.com", "tiktok.com", "youtube.com", "youtu.be", "linkedin.com", "x.com", "twitter.com",
	"google.com/maps", "maps.google.com", "maps.app.goo.gl", "g.page"}

// Report is what Check found.
type Report struct {
	// Problems must be put right before the page is shown.
	Problems []string
	// Notes are only worth a look.
	Notes []string
}

func (r *Report) problem(format string, a ...any) { add(&r.Problems, fmt.Sprintf(format, a...)) }
func (r *Report) note(s string)                   { add(&r.Notes, s) }

func add(list *[]string, s string) {
	if len(*list) < 25 && !slices.Contains(*list, s) {
		*list = append(*list, s)
	}
}

// ToFix is the text to give back to the AI ("" without problems).
func (r Report) ToFix() string {
	if len(r.Problems) == 0 {
		return ""
	}
	return "The page can't be used yet. Please put this right, change nothing else, and give me the whole HTML file again in one code block:\n\n- " +
		strings.Join(r.Problems, "\n- ")
}

// Marks an author may write.
const (
	markForm, markPrices = "form", "prices"
	markPicture          = "picture"
)

var (
	markRe    = regexp.MustCompile(`\{\{\s*([A-Za-z]+)(?:\s*:\s*([A-Za-z0-9_-]+))?\s*\}\}`)
	textMarks = []string{"name", "phone", "email", "address", "price"}
	linkMarks = []string{"call", "whatsapp", "mail", "start"}

	fenceRe = regexp.MustCompile("(?s)```[A-Za-z]*[ \t]*\r?\n(.*?)```")
	langRe  = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)
	moneyRe = regexp.MustCompile(`(?i)(?:\brs\.?|\blkr|රු\.?|ரூ\.?|\$|€|£|\busd|\bsar|\baed)\s?\d`)

	cssComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	cssEscape  = regexp.MustCompile(`\\([0-9A-Fa-f]{1,6})[ \t\r\n\f]?|\\(.)`)
	cssURL     = regexp.MustCompile(`url\(\s*["']?\s*([^"')]*)`)
	safeURL    = regexp.MustCompile(`^[A-Za-z0-9/:._~%?&=+-]+$`)
	dataImage  = regexp.MustCompile(`^data:image/(png|jpeg|webp|gif|avif|svg\+xml)[;,]`)
)

var (
	tagsHTML = set("a abbr address article aside b blockquote body br caption cite code col colgroup dd del details dfn div dl dt em figcaption figure footer h1 h2 h3 h4 h5 h6 " +
		"header hgroup hr i img ins kbd li main mark nav ol p pre q s samp section small span strong sub summary sup table tbody td tfoot th thead time tr u ul var wbr center font")
	tagsSVG = set("svg g path circle ellipse rect line polyline polygon text tspan defs linearGradient radialGradient stop clipPath mask pattern symbol use title desc")
	// what is left out without a word: it does nothing here
	tagsSilent = set("noscript template meta base title head")
	tagsForm   = set("form input select textarea button label fieldset legend option optgroup datalist output")
	void       = set("br col hr img wbr")
	// inline are written as a <div> around the form or the prices
	inline = set("p span h1 h2 h3 h4 h5 h6 b strong i em small font center u")

	attrsHTML = set("class id style title lang dir role hidden href src alt width height loading colspan rowspan scope open start datetime name cite align")
	attrsSVG  = set("class id style role viewBox width height x y x1 y1 x2 y2 cx cy r rx ry d points transform fill fill-rule fill-opacity stroke stroke-width stroke-linecap stroke-linejoin " +
		"stroke-dasharray stroke-dashoffset stroke-opacity stroke-miterlimit opacity offset stop-color stop-opacity gradientUnits gradientTransform clip-path clip-rule mask maskUnits " +
		"patternUnits patternTransform preserveAspectRatio font-size font-weight font-family text-anchor dominant-baseline dx dy href focusable")
)

func set(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}

// Check reads an own page. It is nil when the Report has Problems. The text
// may be a whole answer of an AI, with words around the code.
func Check(src string, rules Rules) (*Own, Report) {
	var r Report
	src = unwrap(src)
	switch {
	case src == "":
		r.problem("There is no page. Copy the whole HTML code, from <!DOCTYPE html> to </html>.")
	case len(src) > MaxOwn:
		r.problem("The page is too large (%d KB, at most %d KB). Don't put pictures into the code: use the {{picture:...}} marks.", len(src)>>10, MaxOwn>>10)
	}
	if len(r.Problems) > 0 {
		return nil, r
	}
	doc, err := html.Parse(strings.NewReader(src))
	if err != nil {
		r.problem("The code can't be read. Give the whole page again, with simpler HTML.")
		return nil, r
	}
	c := &checker{own: &Own{}, rules: rules, r: &r}
	if c.rules.Hosts == nil {
		c.rules.Hosts = SocialHosts
	}
	c.node(doc)
	switch {
	case c.own.body == nil || c.words == 0:
		r.problem("The page is empty. Copy the whole HTML code, from <!DOCTYPE html> to </html>.")
	case c.forms == 0:
		r.problem("The form is missing. Write {{form}} once, on its own in a <div>, where visitors leave their number.")
	case c.forms > 1:
		r.problem("{{form}} is there %d times. Keep one, and let buttons lead to it with href=\"#form\".", c.forms)
	}
	if c.own.Title == "" {
		r.note("The page has no <title>, so your headline is used.")
	}
	if len(r.Problems) > 0 {
		return nil, r
	}
	return c.own, r
}

// unwrap takes the page out of an AI's answer.
func unwrap(s string) string {
	s = strings.TrimSpace(strings.TrimPrefix(s, "\ufeff"))
	best := ""
	for _, m := range fenceRe.FindAllStringSubmatch(s, -1) {
		if len(m[1]) > len(best) {
			best = m[1]
		}
	}
	if strings.Contains(best, "<") {
		s = best
	}
	low := strings.ToLower(s)
	from := strings.Index(low, "<!doctype")
	if from < 0 {
		from = strings.Index(low, "<html")
	}
	if from > 0 {
		s, low = s[from:], low[from:]
	}
	if to := strings.LastIndex(low, "</html>"); to >= 0 && len(low) == len(s) {
		s = s[:to+len("</html>")]
	}
	if !strings.Contains(s, "<") {
		return ""
	}
	return strings.TrimSpace(s)
}

type checker struct {
	own          *Own
	rules        Rules
	r            *Report
	forms, words int
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key && a.Namespace == "" {
			return a.Val
		}
	}
	return ""
}

func content(n *html.Node) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
		}
	}
	return b.String()
}

// node checks n and everything in it. What allowed refuses is a problem, or
// is left out when the page is written.
func (c *checker) node(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		c.text(n)
		return
	case html.ElementNode:
		c.element(n)
		if !allowed(n) && n.DataAtom != atom.Html && n.DataAtom != atom.Head {
			return
		}
	case html.DocumentNode:
	default:
		return
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		c.node(ch)
	}
}

func allowed(n *html.Node) bool {
	if n.Namespace == "svg" {
		return tagsSVG[n.Data]
	}
	return n.Namespace == "" && tagsHTML[n.Data]
}

func (c *checker) element(n *html.Node) {
	own, r := c.own, c.r
	for _, a := range n.Attr {
		if len(a.Key) > 2 && strings.HasPrefix(strings.ToLower(a.Key), "on") {
			r.problem("Programs aren't allowed: take out %s=\"...\" and all JavaScript. Menus and questions can fold open with <details>.", strings.ToLower(a.Key))
		}
	}
	if n.Namespace == "" {
		switch n.Data {
		case "html":
			if l := attr(n, "lang"); langRe.MatchString(l) {
				own.Lang = l
			}
			return
		case "head":
			return
		case "body":
			own.body = n
		case "title":
			own.Title = short(content(n), 120)
			return
		case "meta":
			if strings.EqualFold(attr(n, "name"), "description") {
				own.Text = short(attr(n, "content"), 300)
			}
			return
		case "style":
			css := content(n)
			c.css(css)
			own.styles = append(own.styles, styleTag{attr(n, "media"), css})
			return
		case "script":
			if !strings.Contains(attr(n, "type"), "json") {
				r.problem("Programs aren't allowed: take out <script> and all JavaScript. Menus and questions can fold open with <details>.")
			}
			return
		case "link":
			if rel := strings.ToLower(attr(n, "rel")); strings.Contains(rel, "stylesheet") {
				r.problem("The page loads its look or fonts from another website: take out <link rel=\"stylesheet\">, put all CSS in one <style>, and use fonts that devices have.")
			}
			return
		}
	}
	switch {
	case tagsSilent[n.Data] && n.Namespace == "":
		return
	case tagsForm[n.Data]:
		r.problem("The page has a form or button of its own (<%s>): write {{form}} instead, and make buttons links, such as <a href=\"#form\">.", n.Data)
		return
	case !allowed(n):
		r.problem("<%s> isn't allowed: take it out.", short(n.Data, 30))
		return
	}
	for _, a := range n.Attr {
		if a.Key == "style" {
			c.css(a.Val)
		}
	}
	switch {
	case n.Data == "a":
		c.link(attr(n, "href"))
	case n.Data == "img":
		c.picture(strings.TrimSpace(attr(n, "src")))
	}
}

func short(s string, n int) string {
	s = strings.Join(strings.Fields(markRe.ReplaceAllString(s, "")), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func (c *checker) text(n *html.Node) {
	if strings.TrimSpace(n.Data) != "" {
		c.words++
	}
	for _, m := range markRe.FindAllStringSubmatch(n.Data, -1) {
		switch name := strings.ToLower(m[1]); {
		case name == markForm && m[2] == "":
			c.forms++
			c.block(n, m[0])
		case name == markPrices && m[2] == "":
			c.block(n, m[0])
		case slices.Contains(textMarks, name) && m[2] == "":
		case slices.Contains(linkMarks, name) && m[2] == "":
			c.r.problem("%s is for links: <a href=\"%s\">. To show the number itself, write {{phone}}.", m[0], m[0])
		case name == markPicture:
			c.r.problem("%s is for pictures: <img src=\"%s\" alt=\"...\">.", m[0], m[0])
		default:
			c.r.problem("%s isn't a mark that is known. There are {{form}}, {{prices}}, {{name}}, {{phone}}, {{email}}, {{address}} and {{price}}.", m[0])
		}
	}
	if moneyRe.MatchString(n.Data) {
		c.r.note("A price is typed into the page. It stays as it is when your prices change; {{prices}} and {{price}} are always right.")
	}
}

// block is a mark that becomes more than words.
func (c *checker) block(n *html.Node, mark string) {
	for p := n.Parent; p != nil && p.Type == html.ElementNode; p = p.Parent {
		if p.Namespace != "" || p.Data == "a" || p.Data == "summary" || p.Data == "table" {
			c.r.problem("%s is inside <%s>: put it on its own in a <div>.", mark, p.Data)
			return
		}
	}
}

func (c *checker) link(href string) {
	href = strings.TrimSpace(href)
	if m := markRe.FindStringSubmatch(href); m != nil {
		if name := strings.ToLower(m[1]); m[0] != href || m[2] != "" || !slices.Contains(linkMarks, name) {
			c.r.problem("href=\"%s\" isn't a link. Use {{call}}, {{whatsapp}}, {{mail}}, {{start}} or #form.", short2(href))
		}
		return
	}
	if href == "" || strings.HasPrefix(href, "#") {
		return
	}
	switch u, err := url.Parse(href); {
	case err != nil:
	case u.Scheme == "tel" || u.Scheme == "sms" || strings.EqualFold(u.Host, "wa.me") || strings.HasSuffix(strings.ToLower(u.Host), "whatsapp.com"):
		c.r.problem("A phone number is typed into a link: use href=\"{{call}}\" or href=\"{{whatsapp}}\", which always have the right one.")
		return
	case u.Scheme == "mailto":
		c.r.problem("An email address is typed into a link: use href=\"{{mail}}\", which always has the right one.")
		return
	case u.Scheme == "https" && u.User == nil && c.host(u):
		return
	}
	c.r.problem("The link to %s isn't allowed. Links may lead to #form, to other parts of this page, and to your own pages on social media, with https://.", short2(href))
}

func short2(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	if r := []rune(s); len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return s
}

func (c *checker) host(u *url.URL) bool {
	h := strings.ToLower(u.Hostname())
	return u.Port() == "" && slices.ContainsFunc(c.rules.Hosts, func(ok string) bool {
		ok, path, under := strings.Cut(strings.ToLower(ok), "/")
		if h != ok && !strings.HasSuffix(h, "."+ok) {
			return false
		}
		return !under || u.Path == "/"+path || strings.HasPrefix(u.Path, "/"+path+"/")
	})
}

func (c *checker) picture(src string) {
	if m := markRe.FindStringSubmatch(src); m != nil && m[0] == src {
		switch name := strings.ToLower(m[1]); {
		case name == "logo" && m[2] == "":
			return
		case name == markPicture:
			c.named(m[2])
			return
		}
	} else if dataImage.MatchString(src) {
		return
	}
	c.r.problem("The picture %s isn't one of yours: pictures from other websites can't be shown. Use <img src=\"{{logo}}\">%s.", short2(src), c.offered())
}

func (c *checker) named(name string) {
	if !slices.Contains(c.rules.Pictures, strings.ToLower(name)) {
		c.r.problem("There is no picture called %s%s.", cmp.Or(name, "(no name)"), c.offered())
	}
}

func (c *checker) offered() string {
	if len(c.rules.Pictures) == 0 {
		return ""
	}
	return ", or one of these: {{picture:" + strings.Join(c.rules.Pictures, "}}, {{picture:") + "}}"
}

func (c *checker) css(css string) {
	for _, m := range markRe.FindAllStringSubmatch(css, -1) {
		if strings.EqualFold(m[1], markPicture) {
			c.named(m[2])
		} else {
			c.r.problem("%s doesn't work in CSS.", m[0])
		}
	}
	plain := cssEscape.ReplaceAllStringFunc(cssComment.ReplaceAllString(css, ""), func(s string) string {
		if n, err := strconv.ParseUint(strings.TrimSpace(s[1:]), 16, 32); err == nil {
			return string(rune(n))
		}
		return s[1:]
	})
	plain = strings.ToLower(plain)
	if strings.Contains(plain, "@import") {
		c.r.problem("The CSS loads another file: take out @import and use fonts that devices have.")
	}
	for _, m := range cssURL.FindAllStringSubmatch(plain, -1) {
		u := strings.TrimSpace(m[1])
		if !strings.HasPrefix(u, "#") && !strings.HasPrefix(u, "{{") && !dataImage.MatchString(u) {
			c.r.problem("The CSS loads %s: pictures and fonts from other websites can't be used. For a background write url({{picture:...}}).", short2(cmp.Or(u, "an empty address")))
		}
	}
}

// writer writes an Own with what its marks stand for.
type writer struct {
	b strings.Builder
	v view
	// blocks are the HTML of {{form}} and {{prices}}.
	blocks map[string]string
}

func (o *Own) render(w io.Writer, v view) error {
	x := &writer{v: v, blocks: map[string]string{}}
	for mark, t := range map[string]string{markForm: "ask", markPrices: "plans"} {
		if mark == markPrices && len(v.Plans) == 0 {
			continue
		}
		var b strings.Builder
		if err := pageTmpl.ExecuteTemplate(&b, t, v); err != nil {
			return err
		}
		x.blocks[mark] = b.String()
	}
	b, e := &x.b, html.EscapeString
	title := cmp.Or(o.Title, v.ShareTitle())
	text := cmp.Or(o.Text, v.Text)
	lang := cmp.Or(o.Lang, v.Lang, "en")
	fmt.Fprintf(b, "<!DOCTYPE html>\n<html lang=\"%s\" dir=\"%s\">\n<head>\n<meta charset=\"utf-8\">\n<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n"+
		"<title>%s</title>\n<meta name=\"description\" content=\"%s\">\n<meta property=\"og:type\" content=\"website\">\n<meta property=\"og:site_name\" content=\"%s\">\n"+
		"<meta property=\"og:title\" content=\"%s\">\n<meta property=\"og:description\" content=\"%s\">\n", e(lang), dir(lang), e(title), e(text), e(v.Name), e(title), e(text))
	if v.Address != "" {
		fmt.Fprintf(b, "<meta property=\"og:url\" content=\"%s\">\n<link rel=\"canonical\" href=\"%s\">\n", e(v.Address), e(v.Address))
	}
	if p := v.SharePhoto(); p != "" {
		fmt.Fprintf(b, "<meta property=\"og:image\" content=\"%s\">\n<meta name=\"twitter:card\" content=\"summary_large_image\">\n", e(p))
	}
	fmt.Fprintf(b, "<style>:root{--accent:%s}</style>\n", v.Accent)
	for _, s := range o.styles {
		b.WriteString("<style")
		if s.media != "" {
			fmt.Fprintf(b, " media=\"%s\"", e(s.media))
		}
		b.WriteString(">" + strings.ReplaceAll(x.css(s.css), "</", "<\\/") + "</style>\n")
	}
	b.WriteString("<style>" + ownCSS + "</style>\n</head>\n")
	x.node(o.body)
	b.WriteString("\n</html>\n")
	_, err := io.WriteString(w, b.String())
	return err
}

var ownCSS = style("own")

// picture is the address of a picture that can be written anywhere.
func (x *writer) picture(name string) string {
	u := x.v.Pictures[strings.ToLower(name)]
	if !safeURL.MatchString(u) {
		return ""
	}
	return u
}

func (x *writer) css(css string) string {
	return markRe.ReplaceAllStringFunc(css, func(s string) string {
		return cmp.Or(x.picture(markRe.FindStringSubmatch(s)[2]), "data:,")
	})
}

// words puts what the marks in a text stand for into it.
func (x *writer) words(s string) string {
	c := x.v.Contact
	by := map[string]string{"name": x.v.Name, "phone": c.Phone, "email": c.Email, "address": c.Address, "price": x.v.Price}
	return markRe.ReplaceAllStringFunc(s, func(s string) string { return by[strings.ToLower(markRe.FindStringSubmatch(s)[1])] })
}

func (x *writer) link(href string) string {
	href = strings.TrimSpace(href)
	m := markRe.FindStringSubmatch(href)
	if m == nil {
		return href
	}
	to := ""
	switch c := x.v.Contact; strings.ToLower(m[1]) {
	case "call":
		if c.Phone != "" {
			to = string(tel(c.Phone))
		}
	case "mail":
		if c.Email != "" {
			to = "mailto:" + c.Email
		}
	case "whatsapp":
		to = x.v.WhatsApp
	case "start":
		to = x.v.Start
	}
	return cmp.Or(to, "#form") // a button that leads nowhere is worse
}

func isBlock(n *html.Node) bool {
	if n.Type == html.TextNode {
		for _, m := range markRe.FindAllStringSubmatch(n.Data, -1) {
			if l := strings.ToLower(m[1]); l == markForm || l == markPrices {
				return true
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if isBlock(c) {
			return true
		}
	}
	return false
}

func (x *writer) node(n *html.Node) {
	if n.Type == html.TextNode {
		x.text(n.Data)
		return
	}
	if n.Type != html.ElementNode || !allowed(n) {
		return
	}
	tag := n.Data
	if inline[tag] && isBlock(n) {
		tag = "div"
	}
	if tag == "img" && n.Namespace == "" && !x.image(n) {
		return
	}
	x.b.WriteString("<" + tag)
	x.attrs(n)
	x.b.WriteString(">")
	if void[tag] && n.Namespace == "" {
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		x.node(c)
	}
	x.b.WriteString("</" + tag + ">")
}

// image says whether there is a picture. Without a logo the name is shown.
func (x *writer) image(n *html.Node) bool {
	m := markRe.FindStringSubmatch(attr(n, "src"))
	switch {
	case m == nil:
		return true
	case strings.EqualFold(m[1], "logo"):
		if x.v.Logo == "" {
			x.b.WriteString("<strong>" + html.EscapeString(x.v.Name) + "</strong>")
		}
		return x.v.Logo != ""
	}
	return x.picture(m[2]) != ""
}

func (x *writer) text(s string) {
	at := 0
	for _, m := range markRe.FindAllStringSubmatchIndex(s, -1) {
		name := strings.ToLower(s[m[2]:m[3]])
		if name != markForm && name != markPrices {
			continue
		}
		x.b.WriteString(html.EscapeString(x.words(s[at:m[0]])))
		at = m[1]
		if h := x.blocks[name]; name == markForm {
			x.b.WriteString("<div class=\"lp-form\" id=\"form\">" + h + "</div>")
		} else if h != "" {
			x.b.WriteString("<div class=\"lp-prices\">" + h + "</div>")
		}
	}
	x.b.WriteString(html.EscapeString(x.words(s[at:])))
}

func (x *writer) attrs(n *html.Node) {
	put := func(k, v string) { x.b.WriteString(" " + k + "=\"" + html.EscapeString(v) + "\"") }
	list := attrsHTML
	if n.Namespace == "svg" {
		list = attrsSVG
	}
	for _, a := range n.Attr {
		if a.Namespace != "" || !list[a.Key] && !strings.HasPrefix(a.Key, "aria-") {
			continue
		}
		v := a.Val
		switch {
		case a.Key == "id" && strings.EqualFold(v, "form"): // the form has it
			continue
		case a.Key == "style":
			v = x.css(v)
		case a.Key == "href" && n.Namespace == "svg":
			if !strings.HasPrefix(v, "#") {
				continue
			}
		case a.Key == "href" && n.Data != "a", a.Key == "src" && n.Data != "img", a.Key == "cite":
			continue
		case a.Key == "href":
			if v = x.link(v); strings.HasPrefix(v, "http") {
				put("target", "_blank")
				put("rel", "noopener nofollow")
			}
		case a.Key == "src":
			if m := markRe.FindStringSubmatch(v); m != nil {
				if v = x.v.Logo; !strings.EqualFold(m[1], "logo") {
					v = x.picture(m[2])
				}
			}
		default:
			v = x.words(v)
		}
		put(a.Key, v)
	}
}
