package main

import "testing"

func TestMessage(t *testing.T) {
	if got := message(); got != "ok" {
		t.Fatalf("message() = %q, want ok", got)
	}
}
