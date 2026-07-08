package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestDerefString_NilReturnsEmpty covers the `if s == nil { return "" }` path.
func TestDerefString_NilReturnsEmpty(t *testing.T) {
	assert.Equal(t, "", derefString(nil))
}

func TestDerefString_NonNilReturnsValue(t *testing.T) {
	s := "hello"
	assert.Equal(t, "hello", derefString(&s))
}
