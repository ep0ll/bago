package main

import "testing"

func TestVersion(t *testing.T) {
	if got := version(); got == "" {
		t.Fatal("expected non-empty version")
	}
}
