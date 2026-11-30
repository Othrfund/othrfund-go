package othrfund

import "testing"

func TestStubHasAVersion(t *testing.T) {
	if Version != "0.0.0" {
		t.Fatalf("Version = %q", Version)
	}
}
