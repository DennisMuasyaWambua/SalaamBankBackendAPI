package services

// The segments of the investment universe that are not asset classes.
//
// Every other segment is a row on the asset-class register — a class a
// portfolio may actually hold, with the band an allocation must stay inside
// and the strategic target it aims at. Cash Control is not one of those and
// must never be seeded as one: it is the account the classes draw their cash
// from, so a min/target/max against it would join the Σmin ≤ 100 ≤ Σmax
// arithmetic every allocation is read against (see UniverseFeasibility) and
// start refusing allocations that are perfectly valid. It is also not Cash:
// the Cash class is a position — what the book holds uninvested — while the
// control account is the movement that got it there, read off the ledger
// posting by posting.
//
// It belongs in the universe all the same, since that is where the movements
// those classes cause are read, so it is listed here instead and returned
// alongside the register in the same response. Named by the service rather
// than hardcoded in whatever renders the universe, so a second non-class
// segment added later appears without anyone having to remember that two
// separate lists of segments exist.

// UniverseSegmentCashControl is the Cash Control segment's stable key — what
// the route that serves it is named after, and what a caller builds the
// segment's own address from. Stable the same way an asset class's Code is:
// a rename changes Name, never this.
const UniverseSegmentCashControl = "cash-control"

// UniverseSegment is one segment of the investment universe that the
// asset-class register does not carry.
type UniverseSegment struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// Where the segment's own detail is read from, so what is shown against
	// it and where it came from cannot drift apart.
	Endpoint string `json:"endpoint"`
}

// UniverseSegments is every non-class segment of the universe, in display
// order — listed after the register's own classes by whatever renders it.
func UniverseSegments() []UniverseSegment {
	return []UniverseSegment{
		{
			Key:  UniverseSegmentCashControl,
			Name: "Cash Control",
			Description: "Every custody cash account consolidated into one running balance: " +
				"what the accounts held at the opening date, then every debit and credit since — " +
				"placements out, liquidations and profit in, fees out — each named by the asset " +
				"class that caused it and by the account on the other side of it.",
			Endpoint: "/api/asset-classes/" + UniverseSegmentCashControl,
		},
	}
}
