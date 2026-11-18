package services

import (
	"strings"
	"testing"
)

// A non-class segment is addressed by its own key, in the same space the
// asset classes' own slugs live in, so a key that collided with a class
// code would leave two segments of the universe resolving to one address —
// and whichever lost would be unreachable.
func TestUniverseSegmentKeysDoNotCollideWithAssetClassCodes(t *testing.T) {
	segments := UniverseSegments()
	if len(segments) == 0 {
		t.Fatal("the universe lists no non-class segments — Cash Control is one")
	}

	seen := map[string]bool{}
	for _, segment := range segments {
		switch {
		case strings.TrimSpace(segment.Key) == "":
			t.Error("a segment with no key cannot be addressed")
		case seen[segment.Key]:
			t.Errorf("two segments share the key %q", segment.Key)
		}
		seen[segment.Key] = true

		if strings.TrimSpace(segment.Name) == "" {
			t.Errorf("segment %q has no name to show", segment.Key)
		}
		// The endpoint is what a caller reads the segment's detail from, so
		// it has to be the one the route actually serves.
		if want := "/api/asset-classes/" + segment.Key; segment.Endpoint != want {
			t.Errorf("segment %q is served from %q, want %q", segment.Key, segment.Endpoint, want)
		}

		for _, class := range defaultAssetClasses {
			if strings.EqualFold(segment.Key, class.Code) {
				t.Errorf("segment %q collides with the %s asset class's own code", segment.Key, class.Code)
			}
		}
	}

	if !seen[UniverseSegmentCashControl] {
		t.Errorf("the universe does not list %q — the cash control segment has no way into it",
			UniverseSegmentCashControl)
	}
}

// Cash Control must never become a row on the asset-class register: a band
// against it would join the Σmin ≤ 100 ≤ Σmax arithmetic every allocation
// is read against and start refusing valid ones.
func TestCashControlIsNotSeededAsAnAssetClass(t *testing.T) {
	for _, class := range defaultAssetClasses {
		if strings.Contains(strings.ToUpper(class.Code), "CASH_CONTROL") ||
			strings.EqualFold(class.Name, "Cash Control") {
			t.Errorf("%s is seeded as an asset class — see UniverseSegments for why it cannot be", class.Code)
		}
	}
}
