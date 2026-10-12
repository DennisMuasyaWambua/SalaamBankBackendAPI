package services

import (
	"testing"

	"fundmanagementbackend/internal/models"
)

// isCashAssetClass must key on Code, not IsCashLike: a desk once added a
// Special Fund class also marked cash-like (it absorbs the remainder of a
// partial allocation, same as Cash does), and keying on the flag made the
// universe report the whole book's uninvested cash against it instead of
// what clients actually hold in special funds.
func TestIsCashAssetClassKeysOnCodeNotFlag(t *testing.T) {
	cash := models.AssetClass{Code: "CASH", Name: "Cash", IsCashLike: true}
	if !isCashAssetClass(cash) {
		t.Error("the Cash class itself must report as cash")
	}

	specialFund := models.AssetClass{Code: "SPECIAL_FUND", Name: "Special Fund", IsCashLike: true}
	if isCashAssetClass(specialFund) {
		t.Error("Special Fund marked cash-like must not be treated as the book's literal cash")
	}

	sukuk := models.AssetClass{Code: "SUKUK", Name: "Sukuk", IsCashLike: false}
	if isCashAssetClass(sukuk) {
		t.Error("an ordinary class must not report as cash")
	}

	// Code is matched case- and whitespace-insensitively, the way a class
	// seeded or edited by hand might be stored.
	loose := models.AssetClass{Code: " cash ", Name: "Cash"}
	if !isCashAssetClass(loose) {
		t.Error("Code matching must tolerate case and surrounding whitespace")
	}
}
