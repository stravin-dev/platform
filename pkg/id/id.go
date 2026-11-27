// Package id provides time-ordered UUIDv7 identifiers for Geo-Ready platform entities.
package id

import (
	"fmt"

	"github.com/google/uuid"
)

// Generator produces unique, time-ordered entity identifiers.
type Generator interface {
	NewID() (string, error)
}

// UUIDv7Generator generates RFC 9562 time-ordered UUIDv7 strings.
type UUIDv7Generator struct{}

// NewID generates a new time-ordered UUIDv7 string.
func (UUIDv7Generator) NewID() (string, error) {
	u, err := uuid.NewV7()
	if err != nil {
		return "", fmt.Errorf("generate uuidv7: %w", err)
	}
	return u.String(), nil
}

// defaultGenerator is the package-level Strategy instance used by NewID.
var defaultGenerator Generator = UUIDv7Generator{}

// NewID returns a new time-ordered UUIDv7 identifier.
func NewID() (string, error) {
	return defaultGenerator.NewID()
}

// Parse validates and parses a UUIDv7 identifier string.
func Parse(raw string) (uuid.UUID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, fmt.Errorf("parse id %q: %w", raw, err)
	}
	if u.Version() != 7 {
		return uuid.Nil, fmt.Errorf("parse id %q: expected UUIDv7, got version %d", raw, u.Version())
	}
	return u, nil
}

// IsValid reports whether raw is a valid UUIDv7 identifier.
func IsValid(raw string) bool {
	_, err := Parse(raw)
	return err == nil
}
