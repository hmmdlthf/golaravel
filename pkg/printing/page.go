package printing

import "strconv"

// Roll paper (58 or 80 mm receipt printers) has a width and no length. CSS
// cannot say that: "size: 80mm auto" is not valid, so browsers drop it and
// the printer driver's own paper decides how the page is scaled and cut.
// The page has to give its real length, which only the browser knows once
// the text is laid out, so RollScript measures it before the page prints.

// RollCSS is the page rule for roll paper mm wide: a long page, used as it is
// only when scripts do not run.
func RollCSS(mm int) string {
	return "@page { size: " + strconv.Itoa(mm) + "mm 297mm; margin: 0 }"
}

// RollScript goes at the end of the body of a page that uses RollCSS(mm). It
// sets the page length to the content's. When the page prints several parts
// (copies, tickets), each marked data-roll and on a page of its own, all of
// them get the longest one's length: a driver keeps one paper size per job.
//
// The length is always more than the width, because a wider than long page is
// printed sideways.
func RollScript(mm int) string {
	return `<script>(function () {
  function fit() {
    var px = 96 / 25.4, longest = 0, body = document.body;
    function edges(el) {
      var s = getComputedStyle(el);
      return (parseFloat(s.marginTop) || 0) + (parseFloat(s.marginBottom) || 0);
    }
    var parts = document.querySelectorAll('[data-roll]');
    if (!parts.length) parts = [body];
    for (var i = 0; i < parts.length; i++) {
      var h = parts[i].getBoundingClientRect().height + edges(parts[i]) + (parts[i] === body ? 0 : edges(body));
      if (h > longest) longest = h;
    }
    var length = Math.max(` + strconv.Itoa(mm+1) + `, Math.ceil(longest / px) + 2);
    var style = document.getElementById('roll') || document.head.appendChild(document.createElement('style'));
    style.id = 'roll';
    style.textContent = '@page { size: ` + strconv.Itoa(mm) + `mm ' + length + 'mm; margin: 0 }';
  }
  if (document.readyState === 'complete') fit(); else window.addEventListener('load', fit);
  window.addEventListener('beforeprint', fit);
})();</script>`
}
