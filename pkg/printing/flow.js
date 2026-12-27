// RollFlow prints rows, one under the other, on whatever paper the print dialog has.
//
// A page cannot choose the printer's paper: the dialog does. An @page size of one row therefore
// puts every row on a sheet of its own when the paper is any larger (A4, or a label printer whose
// driver is set to another size). RollFlow sets no size and forces no page of its own: a row moves to
// the next page only when it does not fit on this one.
//
//   <style id="page-size"></style>
//   <div class="roll-run"><div class="roll-row">…</div>…</div>
//   document.getElementById('page-size').textContent = RollFlow.css(100, 25, 3);
//
// - Paper with room for one row gets one row, in the middle, as the printer expects.
// - Paper smaller than a row gets the row made smaller, not cut off.
// - Longer paper gets as many rows as fit, the roll's own gap apart, so they stay on the labels.
// - Sheets such as A4 also get an empty edge, where office printers cannot print.
var RollFlow = {
  // the style for rows of width × height mm with gap mm between one row and the next
  css: function (width, height, gap) {
    var mm = function (v) { return Math.round(v * 100) / 100 + 'mm'; };
    gap = Math.max(0, gap || 0);
    var css = '@page { margin: 0 }\n' +
      '.roll-row { width: ' + mm(width) + '; height: ' + mm(height) + '; overflow: hidden }\n' +
      '@media print {\n' +
      // contain: a browser may not split what is inside a row over two pages
      '.roll-row { contain: size; margin: 0 auto ' + mm(gap) + '; break-inside: avoid; page-break-inside: avoid }\n' +
      '.roll-row:last-child { margin-bottom: 0 }\n' +
      '}\n' +
      // room for one row only: in the middle of the paper
      '@media print and (max-height: ' + mm(2 * height + gap - 0.5) + ') {\n' +
      '.roll-row { margin: max(0mm, (100vh - ' + mm(height) + ') / 2) auto 0; break-after: page; page-break-after: always }\n' +
      '.roll-row:last-child { break-after: auto; page-break-after: auto }\n' +
      '}\n' +
      '@media print and (min-width: ' + mm(Math.max(200, width + 8)) + ') {\n' +
      '.roll-run { padding: 6mm 0; -webkit-box-decoration-break: clone; box-decoration-break: clone }\n' +
      '}';
    // paper smaller than a row, as when a driver rounds 25 mm down: the row shrinks to fit
    for (var part = 98; part >= 30; part -= 2) {
      var less = function (v) { return mm(v * (part + 2) / 100 - 0.01); };
      css += '\n@media print and (max-height: ' + less(height) + '), print and (max-width: ' + less(width) + ') { .roll-row { zoom: ' + part / 100 + ' } }';
    }
    return css;
  }
};
