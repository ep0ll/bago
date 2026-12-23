package main

import "testing"

func TestGreeting(t *testing.T) {
	if got := greeting(); got == "" {
		t.Fatal("expected non-empty greeting")
	}
}
