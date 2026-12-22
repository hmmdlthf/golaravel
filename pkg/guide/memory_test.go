package guide_test

import (
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/guide"
	"github.com/hmmdlthf/golaravel/pkg/guide/guidetest"
)

func TestMemoryStoreContract(t *testing.T) {
	guidetest.RunStoreContract(t, func(t *testing.T) guide.Store { return guide.NewMemoryStore() })
}
