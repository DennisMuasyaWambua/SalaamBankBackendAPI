package services

// A fund stands in the book as a client of its own — Mansa X is one name on
// the register, one set of portfolios, one block of placements — but the
// money behind it belongs to the people who put it there. Each of them holds
// units, and what the fund earns is theirs in proportion to those units.
//
// This is the statement that says so: what a unit is worth as at the last
// valuation, how many each holder has, and what share of the fund's profit
// falls to them. The firm's own share is taken off first — a unit holder
// divides what the fund distributes, not what it grossed.

import (
	"sort"
	"strings"

	"fundmanagementbackend/internal/models"
)

// FundUnitHolder is one participant's position as at the statement date.
type FundUnitHolder struct {
	ClientID    string  `json:"client_id"`
	ClientName  string  `json:"client_name"`
	PortfolioID *string `json:"portfolio_id"`
	Units       float64 `json:"units"`
	// Worked out here from the units themselves rather than read from the
	// stored percentage, so a share left stale by an import can never make
	// the holders add up to anything but the whole fund.
	ParticipationPct float64 `json:"participation_pct"`
	UnitPrice        float64 `json:"unit_price"`
	// Units × unit price: what the holding is worth at the last valuation.
	Value float64 `json:"value"`

	JoinedOn string  `json:"joined_on"`
	ExitedOn *string `json:"exited_on"`
	Active   bool    `json:"active"`
	// Movements inside the statement window, where one was given. A holder
	// who joined or left mid-period is the reason a statement rarely ties to
	// a flat split of the year's profit.
	JoinedInPeriod bool `json:"joined_in_period"`
	ExitedInPeriod bool `json:"exited_in_period"`

	// This holder's share of what the fund distributes, over the whole span
	// of its placements and over the part already earned.
	//
	// Struck on the units held now, not time-weighted over the period: the
	// register keeps each participation's current units and the dates it
	// opened and closed, but no history of units moving in between, so
	// there is nothing to weight by. Where a holder joined or left mid-way
	// their share is therefore the one they hold today applied to the whole
	// term, which JoinedInPeriod and ExitedInPeriod flag so the reader can
	// see it rather than be misled by it.
	ProfitShare       float64 `json:"profit_share"`
	ProfitShareToDate float64 `json:"profit_share_to_date"`
}

// FundUnitHolderStatement is one fund divided among the people who own it.
type FundUnitHolderStatement struct {
	FundID   string `json:"fund_id"`
	FundCode string `json:"fund_code"`
	FundName string `json:"fund_name"`
	// The fund's own base currency, which the unit price and the valuation
	// are in.
	Currency string `json:"currency"`
	// Profit is always in shillings: a fund's placements may be in more than
	// one currency and only a common one can be added up.
	ProfitCurrency string `json:"profit_currency"`

	// The window movements are reported against, where one was given, and
	// the date the position is stated as at.
	From string `json:"from"`
	AsOf string `json:"as_of"`

	// The valuation the unit price comes from. Blank where the fund has no
	// final valuation yet, in which case the price falls back to the AUM the
	// register carries.
	ValuationDate string  `json:"valuation_date"`
	NetAssetValue float64 `json:"net_asset_value"`
	TotalUnits    float64 `json:"total_units"`
	UnitPrice     float64 `json:"unit_price"`
	// True where no final valuation stands behind the unit price, so a
	// screen can say the price is indicative rather than struck.
	Indicative bool `json:"indicative"`

	// What the fund's own placements earned, and what is left to divide
	// among the holders once the firm has taken its share.
	FundProfit          ProfitScheduleFigures `json:"fund_profit"`
	FundProfitToDate    ProfitScheduleFigures `json:"fund_profit_to_date"`
	Distributable       float64               `json:"distributable"`
	DistributableToDate float64               `json:"distributable_to_date"`

	HolderCount int              `json:"holder_count"`
	Holders     []FundUnitHolder `json:"holders"`
}

// FundUnitHolderStatementFor divides one fund among its unit holders as at
// the given date. Pass a from date to have joins and exits inside that window
// flagged; leave it blank for a plain position as at as_of.
func FundUnitHolderStatementFor(fundID, from, asOf string) (*FundUnitHolderStatement, error) {
	fund, err := getFund(fundID)
	if err != nil {
		return nil, err
	}
	at, err := resolveAsOf(asOf)
	if err != nil {
		return nil, err
	}
	from = strings.TrimSpace(from)
	if from != "" {
		if _, err := requiredDate(from); err != nil {
			return nil, BadRequest("from must be a date formatted YYYY-MM-DD")
		}
		from = normaliseDate(from)
	}

	var participants []models.FundClient
	if err := DB.Where("fund_id = ?", fund.ID).Order("joined_on").
		Find(&participants).Error; err != nil {
		return nil, err
	}

	// Only those still in the fund own any of it; an exited participation
	// keeps its units on record but no longer counts towards the split.
	totalUnits := 0.0
	for _, participant := range participants {
		if participant.ExitedOn == nil {
			totalUnits += participant.Units
		}
	}

	// The unit price is struck off the last final valuation. With none, the
	// register's own AUM stands in and the statement says the price is
	// indicative.
	netAssets, valuationDate, indicative := fund.AUM, "", true
	valuation, err := latestFinalValuation(fund.ID)
	if err != nil {
		return nil, err
	}
	if valuation != nil {
		netAssets, valuationDate, indicative = valuation.TotalAssets, valuation.ValuationDate, false
	}
	unitPrice := 0.0
	if totalUnits > 0 {
		unitPrice = round4(netAssets / totalUnits)
	}

	// What the fund earned, over every placement held through it. The client
	// share is the holders' between them; the firm's share is not theirs to
	// divide.
	schedule, err := FundFixedDepositProfitSchedule(fund.ID, at.Format(dateLayout))
	if err != nil {
		return nil, err
	}

	statement := &FundUnitHolderStatement{
		FundID:              fund.ID,
		FundCode:            fund.Code,
		FundName:            fund.Name,
		Currency:            fund.BaseCurrency,
		ProfitCurrency:      baseCurrency,
		From:                from,
		AsOf:                at.Format(dateLayout),
		ValuationDate:       valuationDate,
		NetAssetValue:       round2(netAssets),
		TotalUnits:          totalUnits,
		UnitPrice:           unitPrice,
		Indicative:          indicative,
		FundProfit:          schedule.Total,
		FundProfitToDate:    schedule.EarnedToDate,
		Distributable:       schedule.Total.ClientShare,
		DistributableToDate: schedule.EarnedToDate.ClientShare,
		Holders:             make([]FundUnitHolder, 0, len(participants)),
	}

	names, err := clientNameLookup()
	if err != nil {
		return nil, err
	}

	for _, participant := range participants {
		joined := normaliseDate(participant.JoinedOn)
		var exited *string
		if participant.ExitedOn != nil {
			trimmed := normaliseDate(*participant.ExitedOn)
			exited = &trimmed
		}
		active := exited == nil

		share := 0.0
		if active && totalUnits > 0 {
			share = participant.Units / totalUnits
		}

		holder := FundUnitHolder{
			ClientID:         participant.ClientID,
			ClientName:       names[participant.ClientID],
			PortfolioID:      participant.PortfolioID,
			Units:            participant.Units,
			ParticipationPct: round4(share * 100),
			JoinedOn:         joined,
			ExitedOn:         exited,
			Active:           active,
			// A window only flags what moved inside it; without one there is
			// nothing to be inside of.
			JoinedInPeriod:    from != "" && joined >= from && joined <= statement.AsOf,
			ExitedInPeriod:    from != "" && exited != nil && *exited >= from && *exited <= statement.AsOf,
			UnitPrice:         unitPrice,
			Value:             round2(participant.Units * unitPrice),
			ProfitShare:       round2(statement.Distributable * share),
			ProfitShareToDate: round2(statement.DistributableToDate * share),
		}
		// An exited holding is worth nothing to its former owner, whatever
		// units the record still carries.
		if !active {
			holder.Value = 0
		}
		if active {
			statement.HolderCount++
		}
		statement.Holders = append(statement.Holders, holder)
	}

	// Largest holding first, which is how a register of owners is read; the
	// ones who have left fall to the bottom.
	sort.SliceStable(statement.Holders, func(i, j int) bool {
		if statement.Holders[i].Active != statement.Holders[j].Active {
			return statement.Holders[i].Active
		}
		if statement.Holders[i].Units != statement.Holders[j].Units {
			return statement.Holders[i].Units > statement.Holders[j].Units
		}
		return statement.Holders[i].ClientName < statement.Holders[j].ClientName
	})

	return statement, nil
}
