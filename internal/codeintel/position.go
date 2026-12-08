package codeintel

import (
	"unicode/utf16"
	"unicode/utf8"
)

// Position encodings a server may negotiate (LSP 3.17 positionEncoding). The
// client offers only utf-16, which every server must support, but a server
// that answers another is converted rather than trusted to be wrong.
const (
	encodingUTF16 = "utf-16"
	encodingUTF8  = "utf-8"
	encodingUTF32 = "utf-32"
)

// toEncoding converts a character offset in line from UTF-16 code units to
// the encoding's units. An offset past the end of the line stays past it by
// the same number of units.
func toEncoding(line string, utf16Units int, encoding string) int {
	if encoding == "" || encoding == encodingUTF16 {
		return utf16Units
	}
	units, out := 0, 0
	for _, r := range line {
		if units >= utf16Units {
			return out
		}
		units += utf16Len(r)
		out += unitLen(r, encoding)
	}
	return out + max(utf16Units-units, 0)
}

// fromEncoding converts a character offset in line from the encoding's
// units to UTF-16 code units.
func fromEncoding(line string, units int, encoding string) int {
	if encoding == "" || encoding == encodingUTF16 {
		return units
	}
	seen, out := 0, 0
	for _, r := range line {
		if seen >= units {
			return out
		}
		seen += unitLen(r, encoding)
		out += utf16Len(r)
	}
	return out + max(units-seen, 0)
}

func utf16Len(r rune) int {
	if r == utf8.RuneError {
		return 1
	}
	return utf16.RuneLen(r)
}

func unitLen(r rune, encoding string) int {
	switch encoding {
	case encodingUTF8:
		if r == utf8.RuneError {
			return 1
		}
		return utf8.RuneLen(r)
	case encodingUTF32:
		return 1
	}
	return utf16Len(r)
}

// cutUTF8 is s cut to at most n bytes, on a character boundary.
func cutUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
