package services

// The investment universe, drilled into one asset class: every approved
// placement raised in it, which portfolio and client it belongs to, which
// custodian holds it, and the total — converted to KES the same way every
// other total in this file's family is, so this figure agrees with the
// dashboard's and the portfolio's own.

// AssetClassPlacement is one order in one asset class — open, on
// Placements, or matured into a rollover, on RolledOverPlacements; see
// AssetClassSummary.
type AssetClassPlacement struct {
	OrderID       string  `json:"order_id"`
	OrderNumber   string  `json:"order_number"`
	Status        string  `json:"status"`
	InstrumentID  string  `json:"instrument_id"`
	Counterparty  string  `json:"counterparty"`
	PortfolioID   string  `json:"portfolio_id"`
	PortfolioName string  `json:"portfolio_name"`
	ClientID      string  `json:"client_id"`
	ClientName    string  `json:"client_name"`
	CustodianID   string  `json:"custodian_id"`
	Custodian     string  `json:"custodian"`
	Currency      string  `json:"currency"`
	Amount        float64 `json:"amount"`
	AmountKES     float64 `json:"amount_kes"`
	PriceRate     float64 `json:"price_rate"`
	PlacementDate *string `json:"placement_date"`
	MaturityDate  *string `json:"maturity_date"`
	// Rollover lineage, each named by order number rather than id so the
	// universe reads without a second lookup. RolloverOfOrderNumber is set
	// where this placement is itself what an earlier one rolled into.
	// RolledIntoOrderNumber is set where this placement has since matured
	// into a later one — true only on a row under RolledOverPlacements,
	// since an order carrying both statuses at once cannot exist.
	RolloverOfOrderNumber string `json:"rollover_of_order_number,omitempty"`
	RolledIntoOrderNumber string `json:"rolled_into_order_number,omitempty"`
}

// AssetClassSummary is the total placed in one asset class, book-wide, and
// every placement that makes it up. The caller filters by client or
// custodian client-side — the row already carries both.
//
// The cash-like class carries no placements: cash is never "placed" via an
// order, so it is drilled into by custodian instead — see
// CustodianBalances.
// Private credit carries a second view of the same orders alongside the
// placement rows: a facility is not described by its ticket, so the section
// shows what each one's schedule comes to over its term — see
// PrivateCreditFacilities.
type AssetClassSummary struct {
	AssetClass string                `json:"asset_class"`
	TotalKES   float64               `json:"total_kes"`
	Placements []AssetClassPlacement `json:"placements"`
	// Every placement in this class that has since been rolled over into
	// another one. Excluded from Placements and from TotalKES — it is no
	// longer open money, only the record of what it became — so the
	// universe's totals never move by including it; it exists so a
	// placement's rollover history can still be traced once it has
	// matured, rather than the class simply forgetting it the moment the
	// desk rolls it forward.
	RolledOverPlacements []AssetClassPlacement  `json:"rolled_over_placements,omitempty"`
	CustodianBalances    []CustodianCashBalance `json:"custodian_balances,omitempty"`
	PrivateCredit        *PrivateCreditBook     `json:"private_credit,omitempty"`
	// Property carries its register's own figures instead of placements:
	// the class is originated in that register, not on the blotter.
	Property *PropertySummary `json:"property,omitempty"`
	// Cash's own detail, alongside CustodianBalances: a full statement per
	// custody cash account, read off the general ledger those accounts
	// post to — see CashUniverseStatements for why this is built from the
	// ledger rather than from the simpler figure the balances above use.
	CashStatements []CashAccountStatement `json:"cash_statements,omitempty"`
}

// assetClassPlacementRow is what the join returns, before conversion.
type assetClassPlacementRow struct {
	OrderID       string  `gorm:"column:order_id"`
	OrderNumber   string  `gorm:"column:order_number"`
	Status        string  `gorm:"column:status"`
	RolloverOfID  *string `gorm:"column:rollover_of_id"`
	InstrumentID  string  `gorm:"column:instrument_id"`
	Counterparty  string  `gorm:"column:counterparty"`
	Currency      string  `gorm:"column:currency"`
	Amount        float64 `gorm:"column:amount"`
	PriceRate     float64 `gorm:"column:price_rate"`
	PlacementDate *string `gorm:"column:placement_date"`
	MaturityDate  *string `gorm:"column:maturity_date"`
	PortfolioID   string  `gorm:"column:portfolio_id"`
	PortfolioName string  `gorm:"column:portfolio_name"`
	ClientID      string  `gorm:"column:client_id"`
	CustodianID   string  `gorm:"column:custodian_id"`
	Custodian     string  `gorm:"column:custodian"`
}

// AssetClassPlacements is every approved order raised in one asset class —
// exactly as it was tagged at capture, so it matches what the order form
// offers — each converted from its own currency to KES. Cash is the
// exception: it returns the book's cash balance by custodian instead (see
// custodianCashBalances), since cash is never "placed" via an order — see
// isCashAssetClass for why that test is Cash's own Code, not every class a
// user has marked cash-like.
func AssetClassPlacements(assetClass string) (*AssetClassSummary, error) {
	if class, err := assetClassByName(assetClass); err == nil && isCashAssetClass(*class) {
		// Every posting against every custody cash account, as a statement —
		// no date range given, so each opens on the account's inception and
		// runs to today, the same as opening the account's full history.
		statements, err := CashUniverseStatements("", "", "", "")
		if err != nil {
			return nil, err
		}
		balances, err := custodianCashBalances(statements)
		if err != nil {
			return nil, err
		}
		summary := &AssetClassSummary{
			AssetClass:        assetClass,
			Placements:        []AssetClassPlacement{},
			CustodianBalances: balances,
			CashStatements:    statements,
		}
		for _, balance := range balances {
			summary.TotalKES += balance.AmountKES
		}
		summary.TotalKES = round2(summary.TotalKES)
		return summary, nil
	}

	// Property, like cash, is never placed through an order: it is acquired
	// into its own register, let, revalued and billed there. The universe's
	// property section is that register — see services/property.go and the
	// property page the class opens into — so the class's own total is the
	// register's current value and there are no placements to list.
	if isPropertyAssetClass(assetClass) {
		summary, err := BuildPropertySummary()
		if err != nil {
			return nil, err
		}
		return &AssetClassSummary{
			AssetClass: assetClass,
			TotalKES:   summary.InvestmentBalance,
			Placements: []AssetClassPlacement{},
			Property:   summary,
		}, nil
	}

	// Both statuses — approved and matured-into-a-rollover — so a
	// placement's rollover lineage can be resolved however the chain runs:
	// forward, from a matured leg to what it became, or backward, from an
	// open one to what it replaced. Only Approved ever reaches Placements
	// or TotalKES; see RolledOverPlacements.
	var rows []assetClassPlacementRow
	err := DB.Table("orders").
		Select("orders.id AS order_id, orders.order_number, orders.status, orders.rollover_of_id, "+
			"orders.instrument_id, orders.counterparty, orders.currency, "+
			"orders.amount, orders.price_rate, orders.placement_date, orders.maturity_date, "+
			"portfolios.id AS portfolio_id, portfolios.name AS portfolio_name, portfolios.client_id, "+
			"COALESCE(portfolios.custodian_id, '') AS custodian_id, "+
			"COALESCE(NULLIF(portfolios.custodian, ''), 'Unassigned') AS custodian").
		Joins("JOIN portfolios ON portfolios.id = orders.portfolio_id").
		Where("orders.asset_class = ? AND orders.status IN (?, ?)", assetClass, OrderApproved, OrderRolledOver).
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

	// Resolved by order number rather than id, so the universe names a
	// placement's lineage the same way the blotter does — "ODR000039", not
	// a UUID — without the screen needing a second round trip to look it
	// up. orderNumberByID covers every row this call fetched, which is
	// exactly the set a rollover in this class could point at or from.
	orderNumberByID := make(map[string]string, len(rows))
	successorNumberOf := make(map[string]string, len(rows))
	for _, row := range rows {
		orderNumberByID[row.OrderID] = row.OrderNumber
	}
	for _, row := range rows {
		if row.RolloverOfID != nil {
			successorNumberOf[*row.RolloverOfID] = row.OrderNumber
		}
	}

	summary := &AssetClassSummary{AssetClass: assetClass, Placements: make([]AssetClassPlacement, 0, len(rows))}
	for _, row := range rows {
		amountKES := toUSD(row.Amount, row.Currency, rates)
		placement := AssetClassPlacement{
			OrderID:               row.OrderID,
			OrderNumber:           row.OrderNumber,
			Status:                row.Status,
			InstrumentID:          row.InstrumentID,
			Counterparty:          row.Counterparty,
			PortfolioID:           row.PortfolioID,
			PortfolioName:         row.PortfolioName,
			ClientID:              row.ClientID,
			ClientName:            names[row.ClientID],
			CustodianID:           row.CustodianID,
			Custodian:             row.Custodian,
			Currency:              row.Currency,
			Amount:                row.Amount,
			AmountKES:             round2(amountKES),
			PriceRate:             row.PriceRate,
			PlacementDate:         row.PlacementDate,
			MaturityDate:          row.MaturityDate,
			RolledIntoOrderNumber: successorNumberOf[row.OrderID],
		}
		if row.RolloverOfID != nil {
			placement.RolloverOfOrderNumber = orderNumberByID[*row.RolloverOfID]
		}

		if row.Status == OrderRolledOver {
			summary.RolledOverPlacements = append(summary.RolledOverPlacements, placement)
			continue
		}
		summary.TotalKES += amountKES
		summary.Placements = append(summary.Placements, placement)
	}
	summary.TotalKES = round2(summary.TotalKES)

	// A facility's ticket says almost nothing about it, so private credit
	// gets its schedule-level view of the same orders under the placement
	// rows. A facility whose terms will not expand is still listed there,
	// with the reason against it, so the two views always carry the same
	// orders.
	if isPrivateFinancingClass(assetClass) {
		book, err := PrivateCreditFacilities(assetClass, "")
		if err != nil {
			return nil, err
		}
		summary.PrivateCredit = book
	}
	return summary, nil
}
