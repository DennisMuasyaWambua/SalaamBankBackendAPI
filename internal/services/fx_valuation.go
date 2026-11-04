package services

// The dated side of FX: the rate a valuation on a past date must use.
//
// fx.go answers "what is the rate now" — which is the right question for a
// screen and the wrong one for a valuation. A portfolio valued as at
// 30 September has to be valued on September's rate however many times it is
// re-run, and LatestRate would quietly re-value last quarter at today's.
// Same rule as the price master: store the figure used, read it back by date.
//
// Rates are published on business days, so a date with no row of its own
// takes the last published rate before it, which is what the market means by
// the rate on a weekend. How far back that may reach is bounded by
// fxStaleAfterDays, the window fx.go already uses.

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"

	"gorm.io/gorm"
)

// valuationBaseCurrency is what a portfolio is valued in: shillings, the
// currency CBK quotes every rate against and the one the ledger's base
// amounts are held in.
//
// Deliberately not the accounting module's `baseCurrency`, which is USD. That
// constant is a presentation choice — AUM shown in dollars beside the local
// figure — and converting a valuation to it would restate the book in a
// currency none of it settles in.
const valuationBaseCurrency = "KES"

// RateView is one rate with the date it was published for and how far that is
// from the date asked about.
type RateView struct {
	Currency string        `json:"currency"`
	RateDate string        `json:"rate_date"`
	AsOf     string        `json:"as_of"`
	KESPer   money.Numeric `json:"kes_per_unit"`
	Source   string        `json:"source"`
	AgeDays  int           `json:"age_days"`
	Stale    bool          `json:"stale"`
}

// RateAsAt is the rate to convert one currency on one date.
//
// The base currency returns 1 with no lookup and never goes stale: there is
// no row for shillings per shilling and there should not be.
func RateAsAt(currency, asOf string) (*RateView, error) {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	asOf = normaliseDate(strings.TrimSpace(asOf))
	if asOf == "" {
		asOf = time.Now().Format(dateLayout)
	}

	if currency == "" || currency == valuationBaseCurrency {
		return &RateView{
			Currency: valuationBaseCurrency, RateDate: asOf, AsOf: asOf,
			KESPer: money.NumericFromInt(1), Source: "base currency",
		}, nil
	}

	var rate models.ExchangeRate
	err := DB.Where("currency = ? AND rate_date <= ?", currency, asOf).
		Order("rate_date DESC").First(&rate).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound(fmt.Sprintf(
				"No %s rate was published on or before %s", currency, asOf))
		}
		return nil, err
	}

	rateDate := normaliseDate(rate.RateDate)
	view := &RateView{
		Currency: currency, RateDate: rateDate, AsOf: asOf,
		// Through the decimal type rather than the stored float: everything
		// downstream of a valuation is decimal, and the conversion has to
		// happen once, here, rather than in each caller.
		KESPer:  money.NumericFromFloat(rate.KESPerUnit),
		Source:  rate.Source,
		AgeDays: daysBetweenDates(rateDate, asOf),
	}
	view.Stale = view.AgeDays > fxStaleAfterDays
	return view, nil
}

// ConvertToBaseAsAt converts an amount to shillings on a given date.
//
// Returns the rate used alongside the figure, because a valuation has to
// record what it converted at — a base figure with no rate behind it cannot
// be checked, and next quarter nobody will be able to reconstruct it.
func ConvertToBaseAsAt(amount money.Amount, asOf string) (money.Amount, *RateView, error) {
	rate, err := RateAsAt(amount.Currency, asOf)
	if err != nil {
		return money.Amount{}, nil, err
	}
	if rate.Currency == valuationBaseCurrency {
		return amount, rate, nil
	}
	// Multiply at the calculation scale and round once, at the end. The
	// amount is already in its own currency's cents; the base figure is
	// rounded only when it is presented or posted.
	return amount.Convert(rate.KESPer, valuationBaseCurrency), rate, nil
}

// daysBetweenDates counts calendar days, which is the right unit for a rate:
// fxStaleAfterDays is set at four to cover a long weekend, and converting
// that to business days would double-count the same allowance.
func daysBetweenDates(from, to string) int {
	start, err := time.Parse(dateLayout, from)
	if err != nil {
		return 0
	}
	end, err := time.Parse(dateLayout, to)
	if err != nil {
		return 0
	}
	if end.Before(start) {
		return 0
	}
	return int(end.Sub(start).Hours() / 24)
}
