package printing

import (
	"strings"
	"testing"
)

// The rows of a roll must take the paper of the print dialog: an @page size of one row would put
// every row on a sheet of its own on A4.
func TestFlowScriptSetsNoPaperSize(t *testing.T) {
	_, css, ok := strings.Cut(FlowScript, "var RollFlow = {")
	if !ok {
		t.Fatal("no RollFlow")
	}
	if !strings.Contains(css, "'@page { margin: 0 }") || strings.Contains(css, "size: '") {
		t.Error("the page size must be left to the dialog")
	}
	if !strings.Contains(css, "break-inside: avoid") || !strings.Contains(css, "contain: size") {
		t.Error("a row may be split over two pages")
	}
	// the only forced page is on paper with room for one row
	before, _, _ := strings.Cut(css, "break-after: page")
	if !strings.Contains(before[strings.LastIndex(before, "@media"):], "max-height") {
		t.Error("a row forces a page on long paper")
	}
}
