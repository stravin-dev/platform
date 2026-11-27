package id

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestNewID_ValidAndTimeOrdered(t *testing.T) {
	first, err := NewID()
	if err != nil {
		t.Fatalf("NewID() unexpected error: %v", err)
	}
	if !IsValid(first) {
		t.Fatalf("expected %q to be valid UUIDv7", first)
	}

	time.Sleep(2 * time.Millisecond)

	second, err := NewID()
	if err != nil {
		t.Fatalf("second NewID() unexpected error: %v", err)
	}
	if !IsValid(second) {
		t.Fatalf("expected %q to be valid UUIDv7", second)
	}
	if first >= second {
		t.Fatalf("expected time-ordered IDs, got first=%q >= second=%q", first, second)
	}
}

func TestParse_RejectsNonV7(t *testing.T) {
	v4 := uuid.New().String()
	if IsValid(v4) {
		t.Fatalf("expected UUIDv4 %q to be rejected", v4)
	}
	if _, err := Parse("not-a-uuid"); err == nil {
		t.Fatal("expected error for malformed UUID")
	}
}
