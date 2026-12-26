// Helpers shared by the handler tests.

package handler

import (
	"testing"

	"github.com/Soham-Kakkar/vm-runner/storage"
)

func openTestStore(t *testing.T, dir string) *storage.Store {
	t.Helper()
	store, err := storage.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}
