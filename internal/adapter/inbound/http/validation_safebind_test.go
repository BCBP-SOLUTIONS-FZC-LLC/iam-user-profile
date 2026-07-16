package http

import (
	"errors"
	"testing"
)

// TestSafeBindErrMessage exhaustively covers every classifier branch of
// safeBindErrMessage. Written in-package so we can reach the unexported
// helper without exporting it just for the test.
func TestSafeBindErrMessage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   error
		want string
	}{
		{"nil returns empty", nil, ""},
		{"unknown field surfaces field name", errors.New(`json: unknown field "foo"`), `json: unknown field "foo"`},
		{"cannot unmarshal → type mismatch", errors.New(`json: cannot unmarshal string into Go value of type int`), "malformed JSON body: type mismatch"},
		{"invalid character → syntax", errors.New(`invalid character '}' looking for beginning of value`), "malformed JSON body: invalid syntax"},
		{"unexpected EOF → truncated", errors.New(`unexpected EOF`), "malformed JSON body: truncated"},
		{"unexpected end → truncated", errors.New(`unexpected end of JSON input`), "malformed JSON body: truncated"},
		{"Field validation surfaces field", errors.New(`Key: 'Foo.Bar' Error:Field validation for 'Bar' failed`), `Key: 'Foo.Bar' Error:Field validation for 'Bar' failed`},
		{"validation for surfaces field", errors.New(`validation for 'x' failed`), `validation for 'x' failed`},
		{"default generic body", errors.New(`some other error`), "malformed JSON body"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := safeBindErrMessage(tc.in)
			if got != tc.want {
				t.Fatalf("safeBindErrMessage(%v) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
