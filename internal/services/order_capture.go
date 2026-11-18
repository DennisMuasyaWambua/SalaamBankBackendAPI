package services

import (
	"strings"

	"fundmanagementbackend/internal/models"
)

// How each asset class is captured.
//
// Every order, whatever it is in, has the same core terms: a portfolio, an
// instrument, a side, an amount in some currency, a rate, the day the money
// goes out and the day it comes back. Those are columns on the order, and
// they are why one blotter can hold a sukuk trade, a wakala placement, a
// property purchase, a special-fund subscription and a financing
// disbursement side by side.
//
// What actually differs between classes is the surrounding detail — a
// sukuk's issuer and clean price, a placement's bank, a facility's repayment
// frequency, a property's tenant — and the words the same field goes by: a
// sukuk's rate is a yield, a placement's is a profit rate, and the amount is
// a face value in one and a principal in the other. All of that lives here,
// is served to the capture form, and is what the form renders. Adding a
// class's terms is a change to this file and nothing else: the form, the
// blotter and the stored record all follow from it.

// OrderCaptureField is one asset-class-specific term on the capture form.
type OrderCaptureField struct {
	Key      string   `json:"key"`
	Label    string   `json:"label"`
	Type     string   `json:"type"` // text, number, date or select
	Options  []string `json:"options,omitempty"`
	Hint     string   `json:"hint,omitempty"`
	Required bool     `json:"required"`
}

// OrderCaptureSpec is everything the capture form needs to raise an order in
// one asset class: which sides apply, what the shared terms are called here,
// and the class's own fields.
type OrderCaptureSpec struct {
	AssetClass      string              `json:"asset_class"`
	Sides           []string            `json:"sides"`
	SideLabel       string              `json:"side_label"`
	InstrumentLabel string              `json:"instrument_label"`
	AmountLabel     string              `json:"amount_label"`
	RateLabel       string              `json:"rate_label"`
	PlacementLabel  string              `json:"placement_label"`
	MaturityLabel   string              `json:"maturity_label"`
	Fields          []OrderCaptureField `json:"fields"`
	// Not every class asks for a rationale. An opt-out rather than an
	// opt-in, so a class that says nothing about it is still asked for one,
	// as every class was before this existed.
	HideRationale bool `json:"hide_rationale"`
	// Whether the investment universe carries a class of this name. An order
	// in a class it does not carry is captured and executed normally, but no
	// amount is reported against any class for it, since the universe finds
	// an order by matching its own name against the order's asset class.
	InUniverse bool `json:"in_universe"`
}

// defaultOrderCaptureSpec is what a class the register carries but this file
// says nothing about is captured with: the shared terms, in their neutral
// wording, and no detail of its own.
var defaultOrderCaptureSpec = OrderCaptureSpec{
	Sides:           []string{"BUY", "SELL", "PLACE"},
	SideLabel:       "Side",
	InstrumentLabel: "Instrument / reference",
	AmountLabel:     "Amount",
	RateLabel:       "Price / rate",
	PlacementLabel:  "Placement date",
	MaturityLabel:   "Maturity date",
}

// orderCaptureSpecs is how each class the firm actually deals in is
// captured, keyed by the class's name folded to lower case — the same name
// the order carries and the universe reports against.
var orderCaptureSpecs = map[string]OrderCaptureSpec{
	// A sukuk is captured as the dealing ticket the desk writes: the paper,
	// the transaction, the money, and the coupon profile the clean / dirty
	// split is worked out from. The price is entered on whichever basis the
	// desk was quoted — clean or dirty — and which one it was has to be
	// recorded, since the same number means a different thing under each.
	// The accrued figure follows from the day-count basis and the last
	// coupon date, so the override is only for a counterparty that has
	// quoted its own. It is the one class that states no rationale: the
	// paper's own terms are the case for buying it.
	//
	// The shared rate field is the paper's coupon rate, not a yield: a
	// sukuk's yield is derived from the coupon and the price paid, not
	// entered on its own, so there is one rate field here and not two.
	"sukuk": {
		Sides:           []string{"Buy", "Sell"},
		SideLabel:       "Transaction",
		InstrumentLabel: "ISIN",
		AmountLabel:     "Face Value",
		RateLabel:       "Coupon Rate %",
		PlacementLabel:  "Trade / Settlement Date",
		MaturityLabel:   "Maturity",
		HideRationale:   true,
		Fields: []OrderCaptureField{
			{Key: "issuer", Label: "Issuer", Type: "text", Required: true,
				Hint: "Sovereign or corporate the paper is issued by."},
			{Key: "pricing_basis", Label: "Pricing Basis", Type: "select",
				Options: []string{"Clean Price", "Dirty Price"},
				Hint:    "Whether the price below excludes accrued profit or already carries it."},
			{Key: "price_pct_nominal", Label: "Price (% of nominal)", Type: "number",
				Hint: "Per 100 of face, on the basis named above."},
			{Key: "coupon_frequency", Label: "Coupon Frequency", Type: "select",
				Options: []string{"Semi-annual", "Annual", "Quarterly"}},
			{Key: "day_count_basis", Label: "Day-Count Basis", Type: "select",
				Options: []string{"Actual/360", "Actual/365", "30/360"},
				Hint:    "How accrued profit is apportioned between coupon dates."},
			{Key: "last_coupon_date", Label: "Last Coupon Date", Type: "date",
				Hint: "The last coupon paid before the trade — accrued profit runs from it."},
			{Key: "accrued_profit_override", Label: "Accrued Profit Override (optional)", Type: "number",
				Hint: "Only where the counterparty has quoted its own accrued figure."},
		},
	},
	strings.ToLower(fixedDepositAssetClass): {
		Sides:           []string{"PLACE"},
		InstrumentLabel: "Placement reference",
		AmountLabel:     "Principal",
		RateLabel:       "Profit rate %",
		PlacementLabel:  "Start date",
		MaturityLabel:   "Maturity date",
		Fields: []OrderCaptureField{
			{Key: "bank", Label: "Bank", Type: "text", Required: true,
				Hint: "The institution the deposit is placed with, where it is not the custodian."},
			{Key: "custodian_account", Label: "Custodian account", Type: "text",
				Hint: "The account at the custodian the placement settles through."},
			// The commercial terms the profit schedule is worked out under.
			// Each is optional: left blank, the placement is scheduled on the
			// firm's own terms, which is the ordinary case. They are captured
			// here rather than set firm-wide because a deposit negotiated at a
			// different custody fee, or shared with the client on different
			// terms, must be worked out on its own — see
			// services/fixed_deposit_profit.go.
			{Key: "day_count", Label: "Day count", Type: "select",
				Options: []string{
					"End – start (As specified)",
					"Inclusive (End date – start date +1)",
					"Monthly (calendar month, not anniversary)",
				},
				Hint: "How a period's days held are counted, and how periods themselves are carved up. " +
					"Blank is End – start, as specified — the desk's standard, over windows running from " +
					"the placement's own date each month. Monthly instead windows by the calendar: a stub " +
					"from the placement date to that month's end, a full calendar month at a time after, " +
					"and a final stub from the 1st to maturity."},
			{Key: "custody_fee_basis", Label: "Custody fee basis", Type: "select",
				Options: []string{"Principal (% p.a.)", "Profit (% of profit earned)"},
				Hint: "How the fee below is struck. Blank follows the custodian: BOA prices on the " +
					"profit each month earns, every other custodian on the principal."},
			{Key: "custody_fee_pct", Label: "Custody fee %", Type: "number",
				Hint: "Blank uses the custodian's own rate — BOA 1% of profit, every other custodian the firm's 0.1% p.a. on the principal, " +
					"grossed up by 20% excise duty and then 16% VAT on the charge and that duty together, the way the custodian's own invoice totals it."},
			{Key: "withholding_tax_pct", Label: "Withholding tax % at source", Type: "number",
				Hint: "Deducted from gross profit by the bank. Blank uses the statutory 15% — BOA placements default to none, since what BOA pays over is already final."},
			{Key: "final_withholding_tax_pct", Label: "Withholding tax % final", Type: "number",
				Hint: "The final tax due to KRA on the same gross profit. Blank uses the statutory 15% — BOA placements default to none."},
			{Key: "client_share_pct", Label: "Client share % of net profit", Type: "number",
				Hint: "The firm takes the remainder. Blank uses the standard 80%."},
		},
	},
	"special fund": {
		Sides:           []string{"BUY", "SELL"},
		InstrumentLabel: "Fund name",
		AmountLabel:     "Subscription",
		RateLabel:       "Expected return %",
		PlacementLabel:  "Subscription date",
		MaturityLabel:   "Exit date",
		Fields: []OrderCaptureField{
			{Key: "fund_type", Label: "Special fund type", Type: "select", Required: true,
				Options: []string{"Mansa X", "Private Equity Fund", "Infrastructure Fund",
					"Real Assets Fund", "Other Approved Special Fund"}},
			{Key: "underlying_asset", Label: "Underlying asset", Type: "text",
				Hint: "What the fund itself holds, where it is known."},
			{Key: "expected_profit", Label: "Expected profit", Type: "number",
				Hint: "In the same currency as the subscription."},
		},
	},
	"private credit": {
		Sides:           []string{"PLACE"},
		InstrumentLabel: "Facility reference",
		AmountLabel:     "Principal",
		RateLabel:       "Profit rate %",
		PlacementLabel:  "Disbursement date",
		MaturityLabel:   "Final repayment",
		Fields: []OrderCaptureField{
			{Key: "structure", Label: "Structure", Type: "select", Required: true,
				Options: []string{"Murabaha", "Ijara", "Musharakah", "Diminishing Musharakah",
					"Other Approved Structure"}},
			{Key: "advance", Label: "Advance", Type: "number",
				Hint: "Paid over at the outset, so it is never financed and never scheduled. The schedule amortises the principal less this."},
			// A facility is quoted in years and repayments a year, so either
			// the term or the repayment count will do — whichever is
			// captured fills the other in.
			{Key: "facility_years", Label: "Facility period (years)", Type: "number",
				Hint: "What the term's profit is struck on. Blank works it out from the repayments below."},
			{Key: "repayments", Label: "Number of repayments", Type: "number",
				Hint: "Blank works it out from the facility period and the frequency — four years semi-monthly is 96."},
			{Key: "repayment_frequency", Label: "Repayment frequency", Type: "select",
				Options: []string{"Semi-Monthly", "Monthly", "Quarterly", "Semi-Annual", "Annual"},
				Hint:    "Semi-monthly falls twice a month, on the two days named below."},
			{Key: "semi_monthly_days", Label: "Semi-monthly repayment days", Type: "text",
				Hint: "The two days of the month a semi-monthly facility repays on. Blank uses the 12th and the 24th; \"15,31\" is the 15th and the month's last day."},
			{Key: "first_repayment_date", Label: "First repayment date", Type: "date",
				Hint: "Blank runs the schedule from one period after the money goes out."},
			// Flat is how a facility is quoted and scheduled; reducing
			// balance is the alternative, and must be stated rather than
			// assumed since the two apportion the same total differently.
			{Key: "profit_basis", Label: "Profit basis", Type: "select",
				Options: []string{"Flat", "Reducing Balance"},
				Hint:    "Flat strikes the term's profit once and divides it evenly. Reducing balance works each period's out on what is still owing. Blank is flat."},
			// A facility's custody fee is charged on the profit it earns, not
			// on the principal a twelfth at a time the way a deposit's is — so
			// it is a share of profit like the two below rather than a rate per
			// annum, and is deducted before the client and the firm divide
			// what is left.
			{Key: "custody_fee_pct", Label: "Custody fee % of profit earned", Type: "number",
				Hint: "Charged on the profit each repayment earns, not on the principal. Blank uses the standard 1%."},
			// The split a facility's profit divides on, after the custody fee
			// above. Unlike a deposit's, the manager takes the larger share
			// here — and unlike a deposit's, it may be changed while the
			// facility runs, since a facility is renegotiated over a term
			// measured in years. See UpdatePrivateFinancingSplit.
			{Key: "client_share_pct", Label: "Client share % of net profit", Type: "number",
				Hint: "Of the profit left after the custody fee. The firm takes the remainder. Blank uses the standard 30%."},
			{Key: "security", Label: "Security", Type: "text",
				Hint: "Collateral taken against the facility."},
		},
	},
}

// isPropertyAssetClass reports whether a class is investment property, which
// is originated in its own register rather than on the order blotter.
func isPropertyAssetClass(assetClass string) bool {
	normalised := strings.ToLower(strings.TrimSpace(assetClass))
	return strings.Contains(normalised, "propert") || strings.Contains(normalised, "real estate")
}

// OrderCaptureSpecFor is how one asset class is captured, falling back to the
// neutral spec for a class this file says nothing about.
func OrderCaptureSpecFor(assetClass string) OrderCaptureSpec {
	assetClass = strings.TrimSpace(assetClass)
	spec, ok := orderCaptureSpecs[strings.ToLower(assetClass)]
	if !ok {
		spec = defaultOrderCaptureSpec
	}
	spec.AssetClass = assetClass
	// A class that does not rename the side keeps the neutral word.
	if spec.SideLabel == "" {
		spec.SideLabel = defaultOrderCaptureSpec.SideLabel
	}
	// A class with no terms of its own still answers with an empty list
	// rather than null: the form reads this as a list either way.
	if spec.Fields == nil {
		spec.Fields = []OrderCaptureField{}
	}
	return spec
}

// ListOrderCaptureSpecs is every class an order may be raised in, in the
// order the universe lists them, with the classes this file knows how to
// capture but the universe does not yet carry appended after them. Both are
// offered: a class missing from the register is still a real thing the firm
// deals in, and refusing to capture it would only push the order off the
// system altogether. InUniverse says which is which, so the form can be
// plain about an order that will not be reported against any class.
func ListOrderCaptureSpecs() ([]OrderCaptureSpec, error) {
	classes, err := ListAssetClasses(false)
	if err != nil {
		return nil, err
	}

	specs := make([]OrderCaptureSpec, 0, len(classes)+len(orderCaptureSpecs))
	seen := make(map[string]bool, len(classes))
	for _, class := range classes {
		// Property is not raised here. A building is acquired, let, revalued
		// and billed through its own register — see services/property.go —
		// which holds the tenants, leases, rent invoices and valuations an
		// order has nowhere to put. Offering it on the blotter would give the
		// desk a second, poorer way to record the same asset, so the class is
		// left out of the capture form entirely.
		if isPropertyAssetClass(class.Name) {
			continue
		}
		spec := OrderCaptureSpecFor(class.Name)
		spec.InUniverse = true
		specs = append(specs, spec)
		seen[strings.ToLower(strings.TrimSpace(class.Name))] = true
	}
	for _, name := range []string{"Sukuk", fixedDepositAssetClass, "Special Fund", privateCreditAssetClass} {
		if seen[strings.ToLower(name)] {
			continue
		}
		specs = append(specs, OrderCaptureSpecFor(name))
	}
	return specs, nil
}

// normaliseOrderDetails keeps an order's detail to exactly what its own class
// asks for: anything the spec does not name is dropped rather than stored, so
// a record never carries a field that no screen knows how to read, and a
// field the class insists on is refused when it is missing. See
// attachSukukCounterpartPrice for the one deliberate exception: a key the
// system itself adds afterward, never one a caller can submit here.
func normaliseOrderDetails(assetClass string, details map[string]string) (models.OrderDetails, error) {
	spec := OrderCaptureSpecFor(assetClass)
	if len(spec.Fields) == 0 {
		return nil, nil
	}

	kept := models.OrderDetails{}
	for _, field := range spec.Fields {
		value := strings.TrimSpace(details[field.Key])
		if value == "" {
			if field.Required {
				return nil, BadRequest(field.Label + " is required on a " + spec.AssetClass + " order")
			}
			continue
		}
		kept[field.Key] = value
	}
	if len(kept) == 0 {
		return nil, nil
	}
	return kept, nil
}
