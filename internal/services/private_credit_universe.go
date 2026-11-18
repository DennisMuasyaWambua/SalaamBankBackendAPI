package services

// The investment universe, drilled into private credit.
//
// Every other asset class is adequately described by the ticket it was
// booked on: an amount, a rate, two dates. A facility is not. What a desk
// needs to see of one is what it will actually earn and when — the profit
// struck over its term, what each repayment comes to, how far through the
// term it is, and how the profit divides — none of which is on the ticket
// and all of which falls out of the facility's own schedule.
//
// So the private-credit section of the universe carries a line per facility
// worked out from its schedule, and the book's totals under it, alongside
// the ordinary placement rows every class gets. Clicking one opens its full
// repayment schedule — see PrivateFinancingScheduleFor, which this shares
// its arithmetic with so the two can never disagree.

import (
	"time"

	"fundmanagementbackend/internal/models"
)

// PrivateCreditFacility is one open facility as the universe lists it: the
// terms it was written on, what its schedule comes to over the whole term,
// and how far through that term it has got.
type PrivateCreditFacility struct {
	OrderID       string `json:"order_id"`
	OrderNumber   string `json:"order_number"`
	InstrumentID  string `json:"instrument_id"`
	Counterparty  string `json:"counterparty"`
	Structure     string `json:"structure"`
	PortfolioID   string `json:"portfolio_id"`
	PortfolioName string `json:"portfolio_name"`
	ClientID      string `json:"client_id"`
	ClientName    string `json:"client_name"`
	CustodianID   string `json:"custodian_id"`
	Custodian     string `json:"custodian"`
	Currency      string `json:"currency"`
	Status        string `json:"status"`

	Principal float64 `json:"principal"`
	Advance   float64 `json:"advance"`
	// The principal less the advance: what the schedule amortises.
	FinancedPrincipal float64 `json:"financed_principal"`
	ProfitRate        float64 `json:"profit_rate"`
	// What the whole term earns, and what the facility therefore costs the
	// borrower: the financed principal and that profit together.
	TotalProfit float64 `json:"total_profit"`
	CostPrice   float64 `json:"cost_price"`
	// What one repayment comes to, principal and profit together.
	PaymentPerRepayment float64 `json:"payment_per_repayment"`

	ProfitBasis    string  `json:"profit_basis"`
	Frequency      string  `json:"repayment_frequency"`
	PeriodsPerYear int     `json:"periods_per_year"`
	Years          float64 `json:"years"`
	Repayments     int     `json:"repayments"`
	CustodyFeePct  float64 `json:"custody_fee_pct"`
	// The split in force today. Where it has been renegotiated this is the
	// current figure, not the one every repayment was divided on — the
	// schedule carries that period by period.
	ClientSharePct float64 `json:"client_share_pct"`
	FirmSharePct   float64 `json:"firm_share_pct"`

	DisbursedOn string `json:"disbursed_on"`
	FinalDue    string `json:"final_due"`
	// The next repayment that has not been collected, whether or not it has
	// fallen due, and how many are behind.
	NextDue string `json:"next_due"`
	// How many repayments have been collected, of how many the term has.
	RepaymentsCollected int `json:"repayments_collected"`
	RepaymentsDueUnpaid int `json:"repayments_due_unpaid"`

	PrincipalRepaidToDate float64 `json:"principal_repaid_to_date"`
	ProfitReceivedToDate  float64 `json:"profit_received_to_date"`
	Outstanding           float64 `json:"outstanding"`
	// The whole term's shares, so the section can total what the book earns
	// for the client and what it earns for the firm.
	TotalCustodyFee float64 `json:"total_custody_fee"`
	TotalClient     float64 `json:"total_client_share"`
	TotalFirm       float64 `json:"total_firm_share"`

	// Converted the same way every other universe total is, so a book of
	// facilities in several currencies adds up.
	PrincipalKES   float64 `json:"principal_kes"`
	OutstandingKES float64 `json:"outstanding_kes"`

	// Set where the facility's own terms will not expand into a schedule —
	// no repayment count and no term, say — so the universe can list it and
	// say why rather than leaving it out of the book.
	Unscheduled string `json:"unscheduled,omitempty"`
}

// PrivateCreditBook is the private-credit section of the universe: every
// open facility, and what the book as a whole comes to.
//
// The KES totals are the ones to add up across currencies; the rest are
// sums of each facility's own currency and are meaningful only on a
// single-currency book, which is what the desk actually runs.
type PrivateCreditBook struct {
	Facilities []PrivateCreditFacility `json:"facilities"`

	TotalPrincipal   float64 `json:"total_principal"`
	TotalProfit      float64 `json:"total_profit"`
	TotalCostPrice   float64 `json:"total_cost_price"`
	TotalCustodyFee  float64 `json:"total_custody_fee"`
	TotalClient      float64 `json:"total_client_share"`
	TotalFirm        float64 `json:"total_firm_share"`
	TotalOutstanding float64 `json:"total_outstanding"`

	TotalPrincipalKES   float64 `json:"total_principal_kes"`
	TotalOutstandingKES float64 `json:"total_outstanding_kes"`

	// How many facilities have a repayment due that has not been collected.
	FacilitiesInArrears int `json:"facilities_in_arrears"`
}

// privateCreditRow is what the join returns before each facility's schedule
// is worked out from it.
type privateCreditRow struct {
	OrderID               string              `gorm:"column:order_id"`
	OrderNumber           string              `gorm:"column:order_number"`
	InstrumentID          string              `gorm:"column:instrument_id"`
	Counterparty          string              `gorm:"column:counterparty"`
	Currency              string              `gorm:"column:currency"`
	Amount                float64             `gorm:"column:amount"`
	PriceRate             float64             `gorm:"column:price_rate"`
	Status                string              `gorm:"column:status"`
	PlacementDate         *string             `gorm:"column:placement_date"`
	Details               models.OrderDetails `gorm:"column:details"`
	PrincipalRepaidToDate float64             `gorm:"column:principal_repaid_to_date"`
	ProfitReceivedToDate  float64             `gorm:"column:profit_received_to_date"`
	PortfolioID           string              `gorm:"column:portfolio_id"`
	PortfolioName         string              `gorm:"column:portfolio_name"`
	ClientID              string              `gorm:"column:client_id"`
	CustodianID           string              `gorm:"column:custodian_id"`
	Custodian             string              `gorm:"column:custodian"`
}

// PrivateCreditFacilities is every approved facility raised in the given
// class, each worked up into the line the universe shows.
//
// The class is passed in rather than assumed: an order is tagged with its
// class's name at capture, and facilities raised before the class was
// renamed carry "Private Financing" where today's carry "Private Credit".
// Both are financing facilities and both belong in this section.
func PrivateCreditFacilities(assetClass string, asOf string) (*PrivateCreditBook, error) {
	at, err := resolveAsOf(asOf)
	if err != nil {
		return nil, err
	}

	var rows []privateCreditRow
	err = DB.Table("orders").
		Select("orders.id AS order_id, orders.order_number, orders.instrument_id, "+
			"orders.counterparty, orders.currency, orders.amount, orders.price_rate, "+
			"orders.status, orders.placement_date, orders.details, "+
			"orders.principal_repaid_to_date, orders.profit_received_to_date, "+
			"portfolios.id AS portfolio_id, portfolios.name AS portfolio_name, portfolios.client_id, "+
			"COALESCE(portfolios.custodian_id, '') AS custodian_id, "+
			"COALESCE(NULLIF(portfolios.custodian, ''), 'Unassigned') AS custodian").
		Joins("JOIN portfolios ON portfolios.id = orders.portfolio_id").
		Where("orders.asset_class = ? AND orders.status = ?", assetClass, OrderApproved).
		Order("orders.placement_date DESC NULLS LAST, orders.created_at DESC").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	rates, err := kesRates()
	if err != nil {
		return nil, err
	}
	names, err := clientNameLookup()
	if err != nil {
		return nil, err
	}

	book := &PrivateCreditBook{Facilities: make([]PrivateCreditFacility, 0, len(rows))}
	for _, row := range rows {
		configured := configuredClientSharePctFor(privateCreditAssetClass, row.PlacementDate)
		facility := privateCreditFacilityFor(row, at, configured)
		facility.ClientName = names[row.ClientID]
		facility.PrincipalKES = round2(toUSD(facility.Principal, row.Currency, rates))
		facility.OutstandingKES = round2(toUSD(facility.Outstanding, row.Currency, rates))

		book.Facilities = append(book.Facilities, facility)
		book.TotalPrincipal = round2(book.TotalPrincipal + facility.Principal)
		book.TotalProfit = round2(book.TotalProfit + facility.TotalProfit)
		book.TotalCostPrice = round2(book.TotalCostPrice + facility.CostPrice)
		book.TotalCustodyFee = round2(book.TotalCustodyFee + facility.TotalCustodyFee)
		book.TotalClient = round2(book.TotalClient + facility.TotalClient)
		book.TotalFirm = round2(book.TotalFirm + facility.TotalFirm)
		book.TotalOutstanding = round2(book.TotalOutstanding + facility.Outstanding)
		book.TotalPrincipalKES = round2(book.TotalPrincipalKES + facility.PrincipalKES)
		book.TotalOutstandingKES = round2(book.TotalOutstandingKES + facility.OutstandingKES)
		if facility.RepaymentsDueUnpaid > 0 {
			book.FacilitiesInArrears++
		}
	}
	return book, nil
}

// privateCreditFacilityFor works one facility's line out of its order and
// its own terms, expanding its schedule to do it.
//
// A facility whose terms will not expand into a schedule still gets a line —
// its ticket is real money on the book — with Unscheduled saying what is
// missing, rather than being dropped out of the section and out of its
// totals.
func privateCreditFacilityFor(row privateCreditRow, at time.Time, configuredClientSharePct *float64) PrivateCreditFacility {
	terms := privateFinancingTermsFor(row.Details, configuredClientSharePct)

	facility := PrivateCreditFacility{
		OrderID:               row.OrderID,
		OrderNumber:           row.OrderNumber,
		InstrumentID:          row.InstrumentID,
		Counterparty:          row.Counterparty,
		Structure:             row.Details["structure"],
		PortfolioID:           row.PortfolioID,
		PortfolioName:         row.PortfolioName,
		ClientID:              row.ClientID,
		CustodianID:           row.CustodianID,
		Custodian:             row.Custodian,
		Currency:              row.Currency,
		Status:                row.Status,
		Principal:             round2(row.Amount),
		Advance:               terms.Advance,
		FinancedPrincipal:     round2(row.Amount - terms.Advance),
		ProfitRate:            row.PriceRate,
		ProfitBasis:           terms.ProfitBasis,
		Frequency:             terms.Frequency,
		PeriodsPerYear:        terms.PeriodsPerYear,
		Years:                 terms.Years,
		Repayments:            terms.Repayments,
		CustodyFeePct:         terms.CustodyFeePct,
		ClientSharePct:        terms.ClientSharePct,
		FirmSharePct:          terms.FirmSharePct,
		PrincipalRepaidToDate: round2(row.PrincipalRepaidToDate),
		ProfitReceivedToDate:  round2(row.ProfitReceivedToDate),
		Outstanding:           round2(row.Amount - terms.Advance - row.PrincipalRepaidToDate),
	}
	if row.PlacementDate != nil {
		facility.DisbursedOn = normaliseDate(*row.PlacementDate)
	}

	// The split in force today, which on a renegotiated facility is the
	// latest change rather than the base figure.
	if len(terms.ShareChanges) > 0 {
		current := terms.shareAt(at)
		facility.ClientSharePct = current
		facility.FirmSharePct = round2(100 - current)
	}

	if terms.Repayments <= 0 {
		facility.Unscheduled = "No number of repayments and no facility period, so the term cannot be expanded"
		return facility
	}
	// An order carrying neither a first repayment date nor a disbursement
	// date has nothing to run a schedule from; the message is the one the
	// schedule endpoint itself gives.
	order := models.Order{PlacementDate: row.PlacementDate, Details: row.Details}
	firstDue, err := facilityFirstDue(order, terms)
	if err != nil {
		facility.Unscheduled = "No first repayment date and no disbursement date, so the schedule has nothing to run from"
		return facility
	}

	repayments := buildFacilityRepayments(row.Amount, row.PriceRate, firstDue, at, terms)
	markCollectedRepayments(repayments, row.PrincipalRepaidToDate)
	if len(repayments) == 0 {
		facility.Unscheduled = "The facility's terms expand into no repayments"
		return facility
	}

	for _, repayment := range repayments {
		facility.TotalProfit = round2(facility.TotalProfit + repayment.Profit)
		facility.TotalCustodyFee = round2(facility.TotalCustodyFee + repayment.CustodyFee)
		facility.TotalClient = round2(facility.TotalClient + repayment.ClientShare)
		facility.TotalFirm = round2(facility.TotalFirm + repayment.FirmShare)
		if repayment.Collected {
			facility.RepaymentsCollected++
			continue
		}
		if facility.NextDue == "" {
			facility.NextDue = repayment.DueDate
		}
		if repayment.Due {
			facility.RepaymentsDueUnpaid++
		}
	}
	facility.CostPrice = round2(facility.FinancedPrincipal + facility.TotalProfit)
	facility.PaymentPerRepayment = repayments[0].Total
	facility.FinalDue = repayments[len(repayments)-1].DueDate
	return facility
}
