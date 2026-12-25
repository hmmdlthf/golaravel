package printing

import _ "embed"

// BridgeScript is JavaScript that lets a page print through TraySpool on the same computer, for
// pages that build their documents in the browser. It defines TraySpool; see bridge.js.
//
//go:embed bridge.js
var BridgeScript string
