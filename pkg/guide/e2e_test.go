package guide_test

import (
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/guide"
	"github.com/hmmdlthf/golaravel/pkg/guide/guidetest"
	"github.com/hmmdlthf/golaravel/pkg/support"
)

// TestChatToWalk goes from a chat message to a finished walk through the real
// routes of both packages, on the memory stores. integration/guide_test.go
// runs the same flow on SQL.
func TestChatToWalk(t *testing.T) {
	guidetest.RunChatToWalk(t, guide.NewMemoryStore(), support.NewMemorySupportStore())
}
