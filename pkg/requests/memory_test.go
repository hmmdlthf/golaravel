package requests_test

import (
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/requests"
	"github.com/hmmdlthf/golaravel/pkg/requests/requeststest"
)

func TestMemoryStoreContract(t *testing.T) {
	requeststest.RunStoreContract(t, func(t *testing.T) requests.Store {
		return requests.NewMemoryStore()
	})
}
