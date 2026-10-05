// Package branding carries the firm's own marks, so a document the platform
// produces leaves it on the firm's paper rather than on none.
package branding

import (
	_ "embed"
	"strings"
)

// Logo is the firm's mark on its own — what a report is headed with. The
// registered address and contacts no longer ride along with it at the top of
// a page; they belong in the footer, where Address and Contact put them.
//
//go:embed logo.png
var Logo []byte

// The mark's own pixel size, at the 96 dpi it was drawn for.
const (
	LogoWidthPx  = 400
	LogoHeightPx = 154
)

// LogoHeightFor is the height the mark takes when drawn to a given width, in
// whatever unit that width is given in.
func LogoHeightFor(width float64) float64 {
	return width * float64(LogoHeightPx) / float64(LogoWidthPx)
}

// LogoWidthFor is the width the mark needs to stand a given height — the way
// round a letterhead is usually sized, since the height is what the page can
// spare.
func LogoWidthFor(height float64) float64 {
	return height * float64(LogoWidthPx) / float64(LogoHeightPx)
}

// Letterhead is the full banner: the mark, the registered address and how to
// reach it, as one image. Kept for anything that still wants the firm's
// paper in a single picture; a report heads itself with Logo instead.
//
//go:embed letterhead.png
var Letterhead []byte

const (
	LetterheadWidthPx  = 1200
	LetterheadHeightPx = 176
)

// LetterheadHeightFor is the height the letterhead takes when drawn to a
// given width, in whatever unit that width is given in.
func LetterheadHeightFor(width float64) float64 {
	return width * float64(LetterheadHeightPx) / float64(LetterheadWidthPx)
}

// LegalName is the firm as it is registered.
const LegalName = "Salaam Investment Bank (K) Ltd"

// Address is the registered address, a line at a time, as the letterhead
// sets it out. These are the lines that now sit in a report's footer.
var Address = []string{
	"Britam Tower, 19th Floor",
	"Hospital Road, Upperhill",
	"P.O. BOX 1405 - 00100",
	"Nairobi, Kenya",
}

// Contact is how to reach the firm, a line at a time.
var Contact = []string{
	"M: +254 711 11 60 06",
	"T: +254 (020) 780 5660",
	"E: info@salaaminvestments.com",
	"W: www.salaaminvestments.com",
}

// AddressLine is the registered address on one line, for a footer with a
// single strip to fill rather than a column to stack.
func AddressLine() string {
	return LegalName + " · " + strings.Join(Address, ", ")
}

// ContactLine is the contact details on one line.
func ContactLine() string {
	return strings.Join(Contact, "  ·  ")
}
