// Package branding carries the firm's own marks, so a document the platform
// produces leaves it on the firm's paper rather than on none.
package branding

import _ "embed"

// Letterhead is the banner from the firm's letterhead: the mark, the
// registered address and how to reach it, as one image. It is embedded rather
// than read from disk so an export cannot fail for want of a file, and it is
// the same image on a workbook as on a PDF.
//
//go:embed letterhead.png
var Letterhead []byte

// The letterhead's own pixel size, at the 96 dpi it was drawn for. Keeping the
// ratio here means a document can fit it to a page width without measuring it.
const (
	LetterheadWidthPx  = 1200
	LetterheadHeightPx = 176
)

// LetterheadHeightFor is the height the letterhead takes when drawn to a given
// width, in whatever unit that width is given in.
func LetterheadHeightFor(width float64) float64 {
	return width * float64(LetterheadHeightPx) / float64(LetterheadWidthPx)
}
