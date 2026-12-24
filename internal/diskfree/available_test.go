package diskfree

import "testing"

func TestAvailableForTemp(t *testing.T) {
	free, err := Available(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if free == 0 {
		t.Fatal("expected nonzero free space for temporary directory")
	}
}
