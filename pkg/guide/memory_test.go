package guide_test

import (
	"testing"

	"github.com/golaravel/golaravel/pkg/guide"
	"github.com/golaravel/golaravel/pkg/guide/guidetest"
)

func TestMemoryStoreContract(t *testing.T) {
	guidetest.RunStoreContract(t, func(t *testing.T) guide.Store { return guide.NewMemoryStore() })
}
