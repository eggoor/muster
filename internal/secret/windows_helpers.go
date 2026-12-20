package secret

import (
	"unicode/utf16"
)

// utf16Encode encodes s as a Windows UTF-16 string including a NUL terminator.
func utf16Encode(s string) []uint16 {
	return utf16.Encode([]rune(s + "\x00"))
}

// utf16Decode decodes a NUL-terminated UTF-16 slice to a Go string.
func utf16Decode(s []uint16) string {
	for i, v := range s {
		if v == 0 {
			s = s[0:i]
			break
		}
	}
	return string(utf16.Decode(s))
}

// utf16Ptr returns a pointer to the first element of a NUL-terminated UTF-16
// slice, or nil for an empty slice.
func utf16Ptr(s []uint16) *uint16 {
	if len(s) == 0 {
		return nil
	}
	return &s[0]
}
