package printing

import _ "embed"

// FlowScript is JavaScript for pages that print rows on roll paper, such as labels, through the
// browser's print dialog. It defines RollFlow; see flow.js.
//
//go:embed flow.js
var FlowScript string
