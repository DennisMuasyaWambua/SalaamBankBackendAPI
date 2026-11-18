// Package money is fixed-point money and quantity arithmetic for the ledger
// built in Phase 3 — see docs/PHASE_3_4_SPEC.md §4.1.
//
// Why this exists alongside the float64 the rest of this system uses: the
// guide names floating-point money as one of the places finance systems most
// often fail, and the ledger it specifies posts entries that must balance to
// the cent and reproduce identically years later. float64 cannot promise
// that. The existing tables keep float64 with round2 — rewriting them is a
// migration of its own, not a side effect of adding a package — so the two
// representations meet only at the posting adapter, where the conversion is
// explicit and tested.
//
// Nothing in internal/services uses this yet. It is here first so the ledger
// is built on it from its first line rather than converted later.
package money

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/shopspring/decimal"
)

// The two scales every figure passes through. Intermediate arithmetic keeps
// eight decimals; anything persisted or shown is rounded to two. Prices, FX
// rates and quantities persist at eight — see PHASE_3_4_SPEC.md §4.1 for the
// per-field table this implements.
const (
	CalcScale    int32 = 8
	PresentScale int32 = 2
)

var (
	// ErrCurrencyMismatch is returned rather than silently coercing: adding
	// shillings to dollars is a bug, and the one thing worse than the error
	// is the answer.
	ErrCurrencyMismatch = errors.New("money: currency mismatch")
	ErrNoCurrency       = errors.New("money: amount has no currency")
	ErrDivideByZero     = errors.New("money: divide by zero")
)

/* ---- Numeric: the column type ------------------------------------------ */

// Numeric is a fixed-point number as it sits in a NUMERIC column. It carries
// no currency — the currency lives in its own column beside it, which is what
// lets the balance check in §2.4 group by currency.
type Numeric struct {
	d decimal.Decimal
}

// NewNumeric builds a Numeric from a decimal.
func NewNumeric(d decimal.Decimal) Numeric { return Numeric{d: d} }

// NumericFromString parses a decimal string. Used for API input, where money
// arrives as a string precisely so no float ever touches it.
func NumericFromString(value string) (Numeric, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return Numeric{}, nil
	}
	d, err := decimal.NewFromString(trimmed)
	if err != nil {
		return Numeric{}, fmt.Errorf("money: %q is not a number", value)
	}
	return Numeric{d: d}, nil
}

// NumericFromFloat is the one sanctioned bridge from the legacy float64
// columns. Named to be conspicuous at a call site: every use of it is a place
// where a figure crosses from the old representation into the new one, and
// every one of them belongs in the adapter.
func NumericFromFloat(value float64) Numeric {
	return Numeric{d: decimal.NewFromFloat(value).Round(CalcScale)}
}

// NumericFromInt builds from a whole number.
func NumericFromInt(value int64) Numeric { return Numeric{d: decimal.NewFromInt(value)} }

func (n Numeric) Decimal() decimal.Decimal { return n.d }
func (n Numeric) IsZero() bool             { return n.d.IsZero() }
func (n Numeric) IsNegative() bool         { return n.d.IsNegative() }
func (n Numeric) IsPositive() bool         { return n.d.IsPositive() }
func (n Numeric) Neg() Numeric             { return Numeric{d: n.d.Neg()} }
func (n Numeric) Abs() Numeric             { return Numeric{d: n.d.Abs()} }

func (n Numeric) Add(other Numeric) Numeric { return Numeric{d: n.d.Add(other.d)} }
func (n Numeric) Sub(other Numeric) Numeric { return Numeric{d: n.d.Sub(other.d)} }
func (n Numeric) Mul(other Numeric) Numeric { return Numeric{d: n.d.Mul(other.d)} }

// Div divides, keeping CalcScale digits. Callers that need an exact split
// should use Allocate instead, which loses nothing.
func (n Numeric) Div(other Numeric) (Numeric, error) {
	if other.d.IsZero() {
		return Numeric{}, ErrDivideByZero
	}
	return Numeric{d: n.d.DivRound(other.d, CalcScale)}, nil
}

func (n Numeric) Cmp(other Numeric) int      { return n.d.Cmp(other.d) }
func (n Numeric) Equal(other Numeric) bool   { return n.d.Equal(other.d) }
func (n Numeric) GreaterThan(o Numeric) bool { return n.d.GreaterThan(o.d) }
func (n Numeric) LessThan(o Numeric) bool    { return n.d.LessThan(o.d) }

// Round applies bankers rounding — half to even — at the given scale. Half to
// even rather than half away from zero because a long series of half-up
// roundings drifts upwards, and a ledger that drifts is a ledger that stops
// balancing. See the WE-6 worked example, where 296.875 rounds to 296.88
// because 8 is the even digit.
func (n Numeric) Round(scale int32) Numeric {
	return Numeric{d: n.d.RoundBank(scale)}
}

// Money rounds to the presentation scale: what is persisted in a money column
// and what a statement prints.
func (n Numeric) Money() Numeric { return n.Round(PresentScale) }

// String renders at the calculation scale, which is what goes to the driver:
// a NUMERIC column is told exactly what it is being given.
func (n Numeric) String() string { return n.d.StringFixed(CalcScale) }

// StringFixed renders at a chosen scale, for display.
func (n Numeric) StringFixed(scale int32) string { return n.d.StringFixed(scale) }

// Float is for the legacy float64 columns and for arithmetic that is already
// approximate anyway, such as a percentage on a chart. Never for a figure on
// its way into the ledger.
func (n Numeric) Float() float64 {
	value, _ := n.d.Float64()
	return value
}

// Value writes the number to the driver as a string, so the database parses
// the decimal rather than receiving a float that has already lost digits.
func (n Numeric) Value() (driver.Value, error) { return n.d.StringFixed(CalcScale), nil }

// Scan reads a NUMERIC back. Every shape a driver might hand over is
// accepted, including the float64 a misconfigured column would produce — but
// that path is the one place precision could already have been lost, so it is
// kept narrow and obvious rather than convenient.
func (n *Numeric) Scan(value any) error {
	switch typed := value.(type) {
	case nil:
		n.d = decimal.Zero
		return nil
	case []byte:
		return n.scanString(string(typed))
	case string:
		return n.scanString(typed)
	case int64:
		n.d = decimal.NewFromInt(typed)
		return nil
	case float64:
		n.d = decimal.NewFromFloat(typed)
		return nil
	case decimal.Decimal:
		n.d = typed
		return nil
	default:
		return fmt.Errorf("money: cannot read a number from %T", value)
	}
}

func (n *Numeric) scanString(value string) error {
	if strings.TrimSpace(value) == "" {
		n.d = decimal.Zero
		return nil
	}
	d, err := decimal.NewFromString(value)
	if err != nil {
		return fmt.Errorf("money: cannot read a number from %q", value)
	}
	n.d = d
	return nil
}

// MarshalJSON writes a string, not a JSON number. A JSON number is a float
// once a browser parses it, and 4,339,125.00 is not a value to hand to a
// float — see PHASE_3_4_SPEC.md §3.1.
func (n Numeric) MarshalJSON() ([]byte, error) {
	return json.Marshal(n.d.StringFixed(PresentScale))
}

// UnmarshalJSON accepts a string or a bare number, so a client that sends
// 100 rather than "100.00" is not refused over punctuation.
func (n *Numeric) UnmarshalJSON(data []byte) error {
	var asString string
	if err := json.Unmarshal(data, &asString); err == nil {
		parsed, err := NumericFromString(asString)
		if err != nil {
			return err
		}
		*n = parsed
		return nil
	}
	var asNumber json.Number
	if err := json.Unmarshal(data, &asNumber); err != nil {
		return fmt.Errorf("money: cannot read a number from %s", data)
	}
	parsed, err := NumericFromString(asNumber.String())
	if err != nil {
		return err
	}
	*n = parsed
	return nil
}

// GormDataType tells AutoMigrate what column to make when this type is used
// on a model, so a figure cannot land in a float column by omission.
func (Numeric) GormDataType() string { return "numeric(26,8)" }

/* ---- Amount: a number with a currency ---------------------------------- */

// Amount is a Numeric that knows what it is denominated in. Assembled from
// the amount and currency columns rather than stored as one, since the
// database needs them apart to check that a transaction balances per
// currency.
type Amount struct {
	Number   Numeric
	Currency string
}

// New builds an amount.
func New(number Numeric, currency string) Amount {
	return Amount{Number: number, Currency: normaliseCurrency(currency)}
}

// Parse builds an amount from a decimal string.
func Parse(value, currency string) (Amount, error) {
	number, err := NumericFromString(value)
	if err != nil {
		return Amount{}, err
	}
	return New(number, currency), nil
}

// Zero is nothing, in a stated currency. A zero amount still carries one:
// "0" with no currency cannot be added to anything safely.
func Zero(currency string) Amount { return New(Numeric{d: decimal.Zero}, currency) }

func (a Amount) IsZero() bool     { return a.Number.IsZero() }
func (a Amount) IsNegative() bool { return a.Number.IsNegative() }
func (a Amount) IsPositive() bool { return a.Number.IsPositive() }
func (a Amount) Neg() Amount      { return Amount{Number: a.Number.Neg(), Currency: a.Currency} }
func (a Amount) Abs() Amount      { return Amount{Number: a.Number.Abs(), Currency: a.Currency} }
func (a Amount) String() string   { return a.Number.StringFixed(PresentScale) + " " + a.Currency }

// Add refuses to mix currencies rather than producing a number that means
// nothing.
func (a Amount) Add(other Amount) (Amount, error) {
	if err := a.sameCurrency(other); err != nil {
		return Amount{}, err
	}
	return Amount{Number: a.Number.Add(other.Number), Currency: a.Currency}, nil
}

// Sub is Add's counterpart, under the same rule.
func (a Amount) Sub(other Amount) (Amount, error) {
	if err := a.sameCurrency(other); err != nil {
		return Amount{}, err
	}
	return Amount{Number: a.Number.Sub(other.Number), Currency: a.Currency}, nil
}

// Scale multiplies by a plain number — a rate, a percentage, a quantity. The
// currency is unaffected, which is why this needs no check: 100 KES at 12.5%
// is still shillings.
func (a Amount) Scale(factor Numeric) Amount {
	return Amount{Number: a.Number.Mul(factor), Currency: a.Currency}
}

// Convert restates the amount in another currency at a given rate. The rate
// is applied to the full-precision figure and the result is left at the
// calculation scale: rounding belongs at the point the figure is stored.
func (a Amount) Convert(rate Numeric, toCurrency string) Amount {
	return Amount{Number: a.Number.Mul(rate), Currency: normaliseCurrency(toCurrency)}
}

// Money rounds to two decimals, bankers style — the form that gets persisted.
func (a Amount) Money() Amount {
	return Amount{Number: a.Number.Money(), Currency: a.Currency}
}

// ProRate takes a fraction of an amount as numerator/denominator, doing the
// multiplication first and the division last.
//
// Not a convenience — a correctness rule. Working out the fraction first and
// then scaling by it rounds the fraction to the calculation scale before it
// meets the principal, and on a large principal those lost digits are cents:
// 6,250,000 x (31/365) comes out 2 cents high that way, because 31/365 held
// to 8 decimals is already 5e-9 off and the principal multiplies the error up.
// Dividing last keeps the full precision where it matters. See
// TestCumulativeAccrualSeriesHasNoResidual.
func (a Amount) ProRate(numerator, denominator Numeric) (Amount, error) {
	scaled, err := a.Number.Mul(numerator).Div(denominator)
	if err != nil {
		return Amount{}, err
	}
	return Amount{Number: scaled, Currency: a.Currency}, nil
}

// ProRate is Amount.ProRate for a plain number — a quantity relieved against
// a holding, say — under the same multiply-first rule.
func (n Numeric) ProRate(numerator, denominator Numeric) (Numeric, error) {
	return n.Mul(numerator).Div(denominator)
}

func (a Amount) Cmp(other Amount) (int, error) {
	if err := a.sameCurrency(other); err != nil {
		return 0, err
	}
	return a.Number.Cmp(other.Number), nil
}

func (a Amount) sameCurrency(other Amount) error {
	if a.Currency == "" || other.Currency == "" {
		return ErrNoCurrency
	}
	if a.Currency != other.Currency {
		return fmt.Errorf("%w: %s and %s", ErrCurrencyMismatch, a.Currency, other.Currency)
	}
	return nil
}

// Sum adds a run of amounts, refusing a mixed-currency run. Returns zero in
// no currency for an empty run, which callers should treat as "nothing to
// add" rather than as a figure.
func Sum(amounts ...Amount) (Amount, error) {
	if len(amounts) == 0 {
		return Amount{}, nil
	}
	total := amounts[0]
	for _, amount := range amounts[1:] {
		var err error
		if total, err = total.Add(amount); err != nil {
			return Amount{}, err
		}
	}
	return total, nil
}

/* ---- Allocation: splitting without losing a cent ---------------------- */

// Allocate divides an amount into the given number of parts, to the
// presentation scale, with the remainder spread one cent at a time over the
// earliest parts so the parts add back to exactly the whole.
//
// This is the general form of the rule the fixed-deposit schedule already
// applies by hand — the final period absorbs the residual. A schedule that
// rounded each part independently would not sum to the principal, and the
// difference is what shows up months later as an unexplained balance.
func Allocate(amount Amount, parts int) ([]Amount, error) {
	if parts <= 0 {
		return nil, fmt.Errorf("money: cannot split into %d parts", parts)
	}
	rounded := amount.Money()
	share, err := rounded.Number.Div(NumericFromInt(int64(parts)))
	if err != nil {
		return nil, err
	}
	// Truncated, not rounded: that leaves a residual of the same sign as the
	// total, which is then handed out a cent at a time from the front. Parts
	// come out non-increasing and the last one absorbs the shortfall — the
	// rule the fixed-deposit schedule already follows, where the final period
	// takes the residual rather than an arbitrary middle one.
	share = Numeric{d: share.d.Truncate(PresentScale)}

	allocated := make([]Amount, parts)
	running := Numeric{d: decimal.Zero}
	for i := range allocated {
		allocated[i] = Amount{Number: share, Currency: rounded.Currency}
		running = running.Add(share)
	}

	// One cent at a time, so no single part is off by more than a cent.
	residual := rounded.Number.Sub(running)
	cent := Numeric{d: decimal.New(1, -PresentScale)}
	if residual.IsNegative() {
		cent = cent.Neg()
	}
	for i := 0; !residual.IsZero() && i < parts; i++ {
		allocated[i] = Amount{
			Number:   allocated[i].Number.Add(cent),
			Currency: rounded.Currency,
		}
		residual = residual.Sub(cent)
	}
	if !residual.IsZero() {
		// Cannot happen: the residual is always under one cent per part.
		return nil, fmt.Errorf("money: %s left unallocated over %d parts", residual.String(), parts)
	}
	return allocated, nil
}

/* ---- Quantity ---------------------------------------------------------- */

// Quantity is a holding size: units, nominal, shares. A distinct type from
// Amount on purpose — multiplying two monetary values is always a mistake,
// and the compiler is a better place to catch it than a reconciliation is.
type Quantity struct {
	Number Numeric
}

func NewQuantity(number Numeric) Quantity { return Quantity{Number: number} }

func QuantityFromString(value string) (Quantity, error) {
	number, err := NumericFromString(value)
	if err != nil {
		return Quantity{}, err
	}
	return Quantity{Number: number}, nil
}

func (q Quantity) IsZero() bool     { return q.Number.IsZero() }
func (q Quantity) IsNegative() bool { return q.Number.IsNegative() }
func (q Quantity) IsPositive() bool { return q.Number.IsPositive() }
func (q Quantity) Neg() Quantity    { return Quantity{Number: q.Number.Neg()} }
func (q Quantity) Abs() Quantity    { return Quantity{Number: q.Number.Abs()} }
func (q Quantity) String() string   { return q.Number.StringFixed(CalcScale) }

func (q Quantity) Add(other Quantity) Quantity {
	return Quantity{Number: q.Number.Add(other.Number)}
}

func (q Quantity) Sub(other Quantity) Quantity {
	return Quantity{Number: q.Number.Sub(other.Number)}
}

func (q Quantity) Cmp(other Quantity) int { return q.Number.Cmp(other.Number) }

// Value prices a holding: quantity times a unit price, in the price's own
// currency. The only sanctioned way to turn a quantity into money, so the
// multiplication happens in one place and is tested once.
func (q Quantity) Value(unitPrice Amount) Amount {
	return Amount{Number: q.Number.Mul(unitPrice.Number), Currency: unitPrice.Currency}
}

func normaliseCurrency(currency string) string {
	return strings.ToUpper(strings.TrimSpace(currency))
}
