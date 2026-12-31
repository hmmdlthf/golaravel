// Package printing builds what a business prints on receipt printers: receipts, tickets, slips and
// reports on roll paper.
//
// A Roll is written once and used twice. HTML is a page for the browser's print dialog, exactly as
// wide as the roll and as long as its content. The same page carries the documents TraySpool
// prints without a dialog (https://github.com/hmmdlthf/trayspool), so a client that is connected
// to it takes them from the page, and any other shows the dialog.
//
// BridgeScript lets a page of its own, such as a sheet of labels, talk to TraySpool.
package printing

import (
	"encoding/json"
	"fmt"
	"html"
	"strings"

	"github.com/hmmdlthf/golaravel/pkg/qrcode"
)

// Roll is one or more receipts for a roll of paper.
type Roll struct {
	widthMM int
	paper   Paper // On: a sheet; zero for a roll
	title   string
	locale  string // In
	rtl     bool
	sheets  []*sheet
}

type sheet struct{ blocks []block }

// block is a block of a TraySpool receipt document.
type block struct {
	Type    string   `json:"type"`
	Text    string   `json:"text,omitempty"`
	Align   string   `json:"align,omitempty"`
	Bold    bool     `json:"bold,omitempty"`
	Size    int      `json:"size,omitempty"`
	Invert  bool     `json:"invert,omitempty"`
	Strike  bool     `json:"strike,omitempty"`
	Columns []column `json:"columns,omitempty"`
	Lines   int      `json:"lines,omitempty"`
	Value   string   `json:"value,omitempty"`
	Src     string   `json:"src,omitempty"` // image: its address; the client puts the picture in "image"
	MaxW    float64  `json:"maxWidthMM,omitempty"`
	MaxH    float64  `json:"maxHeightMM,omitempty"`
	asIs    bool     // AsIs
}

type column struct {
	Text  string `json:"text"`
	Width int    `json:"width,omitempty"`
	Align string `json:"align,omitempty"`
	Bold  bool   `json:"bold,omitempty"`
}

// Style changes how a line looks.
type Style func(*block)

// Styles.
var (
	Center Style = func(b *block) { b.Align = "center" }
	Right  Style = func(b *block) { b.Align = "right" }
	Bold   Style = func(b *block) { b.Bold = true }
	Large  Style = func(b *block) { b.Size = 2 }
	Huge   Style = func(b *block) { b.Size = 3 }
	Invert Style = func(b *block) { b.Invert = true } // white on a black bar
	Strike Style = func(b *block) { b.Strike = true } // crossed out
	AsIs   Style = func(b *block) { b.asIs = true }   // a name or a note: In leaves it as it is
)

// NewRoll starts a receipt for paper widthMM wide: 58, or 80 for anything else.
func NewRoll(widthMM int) *Roll {
	if widthMM != 58 {
		widthMM = 80
	}
	return &Roll{widthMM: widthMM, sheets: []*sheet{{}}}
}

// On prints it on another paper. On a sheet it is a column in the middle of the page, one receipt to
// a page, for a till with an ordinary printer. It then has no Documents: TraySpool prints those on
// receipt printers only, so the client shows the print dialog.
func (r *Roll) On(p Paper) *Roll {
	if p.IsRoll() {
		r.paper, r.widthMM = Paper{}, 80
		if p.WidthMM == 58 {
			r.widthMM = 58
		}
		return r
	}
	r.paper = p
	return r
}

func (r *Roll) onSheet() bool { return !r.paper.IsRoll() }

// Title names the page, as the browser shows it.
func (r *Roll) Title(s string) *Roll { r.title = s; return r }

// In puts what is on the roll so far in another language: say translates one line of text, and
// returns what it doesn't know unchanged. Lines with the AsIs style stay as they are. For a language
// that is written from right to left, rtl turns the layout around: labels go on the right, amounts on
// the left. Call it once, last.
func (r *Roll) In(locale string, rtl bool, say func(string) string) *Roll {
	r.locale, r.rtl = locale, rtl
	r.title = say(r.title)
	line := func(s string) string {
		text := strings.TrimLeft(s, " \u00a0")
		if text == "" {
			return s
		}
		return s[:len(s)-len(text)] + say(text)
	}
	for _, s := range r.sheets {
		for i := range s.blocks {
			b := &s.blocks[i]
			if b.asIs {
				continue
			}
			lines := strings.Split(b.Text, "\n")
			for i := range lines {
				lines[i] = line(lines[i])
			}
			b.Text = strings.Join(lines, "\n")
			for i := range b.Columns {
				b.Columns[i].Text = line(b.Columns[i].Text)
			}
		}
	}
	return r
}

// mirrored is b as a right-to-left receipt document prints it.
func (b block) mirrored() block {
	turn := func(align string) string {
		switch align {
		case "", "left":
			return "right"
		case "right":
			return "left"
		}
		return align
	}
	switch b.Type {
	case "text":
		b.Align = turn(b.Align)
	case "row":
		cols := make([]column, len(b.Columns))
		for i, c := range b.Columns {
			c.Align = turn(c.Align)
			cols[len(cols)-1-i] = c
		}
		b.Columns = cols
	}
	return b
}

// WidthMM is the paper's width.
func (r *Roll) WidthMM() int { return r.widthMM }

// Next cuts the paper and starts another receipt. It does nothing on an empty one.
func (r *Roll) Next() *Roll {
	if len(r.last().blocks) > 0 {
		r.sheets = append(r.sheets, &sheet{})
	}
	return r
}

func (r *Roll) last() *sheet { return r.sheets[len(r.sheets)-1] }

func (r *Roll) add(b block, styles []Style) *Roll {
	for _, s := range styles {
		s(&b)
	}
	s := r.last()
	s.blocks = append(s.blocks, b)
	return r
}

// Text adds a paragraph. Newlines are kept; an empty text adds nothing.
func (r *Roll) Text(s string, styles ...Style) *Roll {
	if s == "" {
		return r
	}
	return r.add(block{Type: "text", Text: s}, styles)
}

// Indent adds a paragraph set in from the left, for the details of the line above it.
func (r *Roll) Indent(s string, styles ...Style) *Roll {
	if s == "" {
		return r
	}
	return r.Text("\u00a0\u00a0"+s, styles...)
}

// Pair adds a line with a label on the left and a value on the right.
func (r *Roll) Pair(label, value string, styles ...Style) *Roll {
	return r.add(block{Type: "row", Columns: []column{{Text: label, Width: 3}, {Text: value, Width: 2, Align: "right"}}}, styles)
}

// Divider adds a line across the paper.
func (r *Roll) Divider() *Roll { return r.add(block{Type: "divider"}, nil) }

// Space adds blank lines.
func (r *Roll) Space(lines int) *Roll { return r.add(block{Type: "space", Lines: lines}, nil) }

// Image adds a centred picture by its address, such as a logo, at most 22 mm high. An empty address
// adds nothing. The documents name the address in "src": the client that prints them loads the
// picture and puts it in "image", or drops the block.
func (r *Roll) Image(src string) *Roll {
	if src == "" {
		return r
	}
	return r.add(block{Type: "image", Src: src, Align: "center", MaxW: float64(r.widthMM-8) * .6, MaxH: 22}, nil)
}

// QR adds a centred QR code. An empty value, or one too long for a code, adds nothing.
func (r *Roll) QR(value string) *Roll {
	if value == "" || len(value) > maxQR {
		return r
	}
	return r.add(block{Type: "qr", Value: value}, nil)
}

// maxQR is the most bytes of a QR code at the correction level the printed ones use.
const maxQR = 2331

// Drawer opens the cash drawer after printing. The print dialog cannot do it.
func (r *Roll) Drawer() *Roll { return r.add(block{Type: "drawer"}, nil) }

// Documents are the receipt documents, one per receipt, each ending with a cut. There are none on a
// sheet (On).
func (r *Roll) Documents() []any {
	out := []any{}
	if r.onSheet() {
		return out
	}
	for _, s := range r.sheets {
		if len(s.blocks) == 0 {
			continue
		}
		blocks := s.blocks[:len(s.blocks):len(s.blocks)]
		if r.rtl {
			blocks = make([]block, len(s.blocks))
			for i, b := range s.blocks {
				blocks[i] = b.mirrored()
			}
		}
		out = append(out, struct {
			Version string  `json:"version"`
			RollMM  int     `json:"rollMM"`
			Blocks  []block `json:"blocks"`
		}{"1", r.widthMM, append(blocks, block{Type: "cut"})})
	}
	return out
}

// DocumentsID is the id of the element of a page from HTML that holds its Documents, as JSON.
const DocumentsID = "print-documents"

// HTML is the page for the browser's print dialog, one printed page per receipt.
func (r *Roll) HTML() string {
	body, font := 72, 12
	if r.widthMM == 58 {
		body, font = 48, 11
	}
	page := RollCSS(r.widthMM)
	column := fmt.Sprintf("width: %dmm; margin: 0 4mm; padding: 4mm 0", body)
	if r.onSheet() {
		page, font = r.paper.CSS(), 13
		column = "max-width: 120mm; margin: 0 auto; padding: 0"
	}
	attrs, rtl := "", ""
	if r.locale != "" {
		attrs = ` lang="` + html.EscapeString(r.locale) + `"`
	}
	if r.rtl {
		attrs += ` dir="rtl"`
		// a name in Latin letters reads from the left, but stays on its side
		rtl = "\n.text, td { unicode-bidi: plaintext; text-align: right } .center { text-align: center } .right { text-align: left }"
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<!doctype html><html%s><head><meta charset="utf-8"><title>%s</title><style>
%s
body { margin: 0; color: #000; font: %dpx/1.35 ui-monospace, Menlo, Consolas, monospace }
.sheet { %s; break-after: page; page-break-after: always }
.sheet:last-of-type { break-after: auto; page-break-after: auto }
.text { white-space: pre-wrap; overflow-wrap: anywhere }
.center { text-align: center } .right { text-align: right } .bold { font-weight: 700 }
.s2 { font-size: 1.7em; line-height: 1.2 } .s3 { font-size: 2.5em; line-height: 1.15 }
.invert { background: #000; color: #fff; print-color-adjust: exact; -webkit-print-color-adjust: exact }
.strike { text-decoration: line-through }
table { width: 100%%; border-collapse: collapse; table-layout: fixed } td { vertical-align: top; padding: 1px 0; overflow-wrap: anywhere; white-space: pre-wrap }
hr { border: 0; border-top: 1px dashed #000; margin: 6px 0 }
.qr svg { display: block; width: 50%%; height: auto; margin: 4px auto }
img { display: block; margin: 0 auto 4px; max-width: 60%%; max-height: 22mm }%s
</style></head><body>`, attrs, html.EscapeString(r.title), page, font, column, rtl)
	for _, s := range r.sheets {
		if len(s.blocks) == 0 {
			continue
		}
		b.WriteString(`<div class="sheet" data-roll>`)
		for _, bl := range s.blocks {
			bl.html(&b)
		}
		b.WriteString(`</div>`)
	}
	if r.onSheet() {
		b.WriteString(`</body></html>`)
		return b.String()
	}
	// json.Marshal escapes <, > and &, so the documents cannot end the element.
	docs, err := json.Marshal(r.Documents())
	if err != nil {
		docs = []byte("[]")
	}
	fmt.Fprintf(&b, `<script type="application/json" id="%s">%s</script>`, DocumentsID, docs)
	b.WriteString(RollScript(r.widthMM) + `</body></html>`)
	return b.String()
}

func (b block) html(out *strings.Builder) {
	cls := []string{}
	if b.Align != "" && b.Align != "left" {
		cls = append(cls, b.Align)
	}
	if b.Bold {
		cls = append(cls, "bold")
	}
	if b.Size > 1 {
		cls = append(cls, fmt.Sprintf("s%d", b.Size))
	}
	if b.Invert {
		cls = append(cls, "invert")
	}
	if b.Strike {
		cls = append(cls, "strike")
	}
	switch b.Type {
	case "text":
		fmt.Fprintf(out, `<div class="%s">%s</div>`, strings.Join(append([]string{"text"}, cls...), " "), html.EscapeString(b.Text))
	case "row":
		total := 0
		for _, c := range b.Columns {
			total += max(c.Width, 1)
		}
		open := "<table>"
		if len(cls) > 0 {
			open = `<table class="` + strings.Join(cls, " ") + `">`
		}
		out.WriteString(open + "<colgroup>")
		for _, c := range b.Columns {
			fmt.Fprintf(out, `<col style="width:%.1f%%">`, float64(max(c.Width, 1))*100/float64(total))
		}
		out.WriteString("</colgroup><tr>")
		for _, c := range b.Columns {
			td := "<td>"
			if c.Align == "right" {
				td = `<td class="right">`
			}
			out.WriteString(td + html.EscapeString(c.Text) + "</td>")
		}
		out.WriteString("</tr></table>")
	case "divider":
		out.WriteString("<hr>")
	case "space":
		fmt.Fprintf(out, `<div style="height:%.2fem"></div>`, float64(max(b.Lines, 1))*1.35)
	case "qr":
		if svg, err := qrcode.SVG(b.Value); err == nil {
			out.WriteString(`<div class="qr">` + svg + `</div>`)
		}
	case "image":
		fmt.Fprintf(out, `<img src="%s" alt="">`, html.EscapeString(b.Src))
	}
}
