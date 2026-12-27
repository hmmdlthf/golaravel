package landing

import (
	"cmp"
	"fmt"
	"strings"
)

// Brief is what Prompt tells an AI about a page.
type Brief struct {
	// Name is whose page it is, What they sell, and For who should read it:
	// "restaurants and cafés".
	Name, What, For string
	// Goal is what the visitor should do ("leave their phone number" when
	// empty).
	Goal string
	// Style is how it should look and sound. Color is theirs (#rrggbb).
	Style, Color string
	// Lang is the language's code, Language its name ("en", "English" when
	// empty).
	Lang, Language string
	// Facts are the only things the page may promise, Questions what people
	// ask.
	Facts, Questions []Point
	// Pictures it may show, by the name of their mark.
	Pictures []Picture
	// Logo says that there is one, Prices that prices are shown, and Start
	// that people can sign up by themselves.
	Logo, Prices, Start bool
	// Wish is anything else, in the owner's words.
	Wish string
	// Theme starts from a ready-made look (its ID). Optional.
	Theme string
	// Hosts as in Rules.
	Hosts []string
	// Page is the HTML of a page to change instead of making a new one.
	Page string
}

// Rules are what Check takes for a page made from the brief.
func (b Brief) Rules() Rules {
	r := Rules{Hosts: b.Hosts}
	for _, p := range b.Pictures {
		r.Pictures = append(r.Pictures, p.Name)
	}
	return r
}

// NamedPrompt is one of Prompts.
type NamedPrompt struct{ Name, About, Text string }

// Prompts are the usual pages to ask for: about what b says, an offer, the
// owner, like the ready-made look b.Theme, and a change of page ("": none).
func Prompts(b Brief, page string) []NamedPrompt {
	b.Page = ""
	look, wish := b.Theme, b.Wish
	b.Theme = ""
	out := []NamedPrompt{{"A page about it", "For everyone who hears of you: what it is, what it does for them, and the form.", Prompt(b)}}
	with := func(name, about, extra string, change func(*Brief)) {
		x := b
		x.Wish = strings.TrimSpace(extra + " " + wish)
		if change != nil {
			change(&x)
		}
		out = append(out, NamedPrompt{name, about, Prompt(x)})
	}
	with("One offer or season", "Write in the prompt what you offer and until when.", "The page is about one offer. The offer: [WRITE HERE WHAT YOU OFFER AND UNTIL WHEN]. Say it in the headline, with the last day, and lead every button to the form.", nil)
	with("About you and your business", "Write in the prompt who you are, since when, and where.", "The page is first about the people behind it, because customers buy from people they trust. About them: [WRITE HERE WHO YOU ARE, SINCE WHEN, WHERE, AND WHAT YOU DO FOR CUSTOMERS]. After that, what they offer.", nil)
	for _, t := range themes {
		if t.ID == look {
			with("Like the ready-made page", "The look you chose ("+t.Name+") as a start, made your own.", "", func(x *Brief) { x.Theme = look })
		}
	}
	if page != "" {
		with("Change the page you have", "Write in the prompt what should be different.", "", func(x *Brief) {
			x.Page, x.Wish = page, cmp.Or(wish, "[WRITE HERE WHAT SHOULD BE DIFFERENT]")
		})
	}
	return out
}

// Picture is one that {{picture:<Name>}} stands for.
type Picture struct{ Name, About string }

// Prompt is a text to paste into any AI. What it answers passes Check when it
// keeps to the rules in it.
func Prompt(b Brief) string {
	var s strings.Builder
	p := func(format string, a ...any) { fmt.Fprintf(&s, format+"\n", a...) }
	line := func(t string) string { return strings.Join(strings.Fields(t), " ") }
	lang, code := cmp.Or(b.Language, "English"), cmp.Or(b.Lang, "en")
	if b.Page == "" {
		p("Design and write a landing page: one HTML file, ready to publish.")
	} else {
		p("Change the landing page at the end of this message. What should be different: %s", cmp.Or(line(b.Wish), "make it better"))
		p("Keep everything else as it is.")
		b.Wish = ""
	}
	p("")
	p("ABOUT IT")
	p("- Whose page: %s", line(b.Name))
	p("- What they offer: %s", line(b.What))
	if b.For != "" {
		p("- Who reads it: %s", line(b.For))
	}
	p("- What the reader should do: %s", cmp.Or(line(b.Goal), "leave their phone number in the form"))
	p("- Language: %s. Write everything in it, in short, plain sentences, and start the file with <html lang=\"%s\">.", lang, code)
	if b.Style != "" {
		p("- Style: %s", line(b.Style))
	}
	if b.Color != "" {
		p("- Their colour: %s. Build the colours around it, with text that is easy to read on them.", b.Color)
	}
	for _, t := range themes {
		if t.ID == b.Theme {
			p("- Start from the look \"%s\": %s", t.Name, lookWords[t.ID])
		}
	}
	if b.Wish != "" {
		p("- They also want: %s", line(b.Wish))
	}
	if len(b.Facts) > 0 {
		p("")
		p("WHAT IS TRUE. Promise nothing else: no made-up customers, reviews, numbers, awards, guarantees or discounts.")
		for _, f := range b.Facts {
			p("- %s: %s", line(f.Title), line(f.Text))
		}
	}
	if len(b.Questions) > 0 {
		p("")
		p("QUESTIONS PEOPLE ASK. Use those that fit.")
		for _, q := range b.Questions {
			p("- %s %s", line(q.Title), line(q.Text))
		}
	}
	p("")
	p("MARKS. Write them exactly like this. The website puts the real thing there, so don't type a phone number, an address or a price yourself.")
	p("- {{form}}: the form where visitors leave their number. Write it exactly once, on its own in a <div> about 600px wide. Don't write a form yourself.")
	if b.Prices {
		p("- {{prices}}: the plans with their prices, on its own in a <div> at least 700px wide. {{price}}: a few words, such as \"From ... a month\".")
	}
	p("- {{name}}, {{phone}}, {{email}}, {{address}}: in the text.")
	links := "href=\"{{call}}\", href=\"{{whatsapp}}\", href=\"{{mail}}\""
	if b.Start {
		links += ", href=\"{{start}}\" (sign up now)"
	}
	p("- Buttons are links: href=\"#form\" for the main one, and %s.", links)
	if b.Logo {
		p("- <img src=\"{{logo}}\" alt=\"{{name}}\">: their logo.")
	} else {
		p("- They have no logo. Write {{name}} at the top.")
	}
	if len(b.Pictures) > 0 {
		p("- Pictures, as <img src=\"{{picture:NAME}}\" alt=\"...\"> or in CSS as url({{picture:NAME}}). These are all there are:")
		for _, x := range b.Pictures {
			p("  - {{picture:%s}}: %s", x.Name, line(x.About))
		}
	}
	p("")
	p("RULES. A page that breaks one is refused.")
	p("1. One file, with all CSS in one <style>. No JavaScript at all: no <script>, no onclick. Menus and questions fold open with <details> and <summary>.")
	p("2. Nothing from other websites: no Google Fonts, no icon fonts, no CSS libraries, no pictures by address. Use fonts that devices have. Draw icons as inline <svg>.")
	p("3. No <form>, <input>, <button>, <iframe>, <video> or <audio>.")
	hosts := b.Hosts
	if hosts == nil {
		hosts = SocialHosts
	}
	p("4. Links lead only to #form, to other parts of the page, to the marks above, or with https:// to their own pages on %s.", strings.Join(hosts, ", "))
	p("5. It must look right on a phone 360px wide first, then on a computer. Nothing may be wider than the screen.")
	p("6. The form takes the page's font. You may set these on its <div>: --form-text, --form-button, --form-button-text, --form-radius.")
	p("7. Under 100 KB.")
	p("")
	if b.Page != "" {
		p("Answer with the whole changed file in one code block and nothing after it. The page now:")
		p("")
		p("```html")
		p("%s", unwrap(b.Page))
		p("```")
		return s.String()
	}
	p("Give a real design, not a template: a clear idea for the top of the page, one strong headline, and no more parts than are needed. Answer with the whole file in one code block and nothing after it.")
	return s.String()
}

// lookWords tell an AI what a theme looks like.
var lookWords = map[string]string{
	"clean":   "white, a pale tint of the colour at the top, words on one side and a picture on the other, soft corners.",
	"counter": "the top is split: a dark shade of the colour with very large white words on one side, a picture filling the other from edge to edge. Square corners.",
	"night":   "dark blue-black, words in the middle, round buttons in a light shade of the colour, a large picture below them.",
	"letter":  "white, serif letters, everything in one narrow column, thin double lines, like a letter on good paper.",
	"poster":  "the top is filled with the colour, with a headline as large as the screen allows and very few words.",
	"prices":  "warm off-white, a short headline, and the prices right under it; the plan in the middle is dark.",
}
