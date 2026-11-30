package services

import (
	"io"
	"slices"
	"strconv"
	"strings"

	"fundmanagementbackend/internal/models"

	"github.com/xuri/excelize/v2"
)

// Reading an opening-balance workbook like the one a back-office hands over
// when a client is being onboarded off paper — an "Account / DR / CR" sheet,
// the same shape CreateOpeningBalanceBatch already takes as lines.
//
// Parsing never writes anything: it only guesses each row's account the
// same way resolveOpeningBalanceLineAccount would (client trust funds,
// custodian cash, an asset class's own investment account, or an exact
// match on the chart of accounts), so a row it cannot place comes back
// unmatched for the preparer to complete by hand rather than guessed at.
// This only works well when the sheet stays close to that one's shape — one
// label column, one Debit column, one Credit column, with those exact
// headings somewhere in its first few rows.

// OpeningBalanceWorkbookRow is one line the workbook suggests. Matched is
// false when nothing in the chart, the custodian register or the asset
// class register could be matched to the row's own label — the caller
// fills in Kind and its own parameters by hand in that case, the same as
// any other line in CreateOpeningBalanceBatchInput.
type OpeningBalanceWorkbookRow struct {
	RowLabel       string  `json:"row_label"`
	Debit          float64 `json:"debit"`
	Credit         float64 `json:"credit"`
	Kind           string  `json:"kind,omitempty"`
	AssetClassCode string  `json:"asset_class_code,omitempty"`
	CustodianID    string  `json:"custodian_id,omitempty"`
	Custodian      string  `json:"custodian,omitempty"`
	Currency       string  `json:"currency,omitempty"`
	AccountCode    string  `json:"account_code,omitempty"`
	AccountName    string  `json:"account_name,omitempty"`
	Matched        bool    `json:"matched"`
}

// OpeningBalanceWorkbookPreview is what one sheet resolved to. Nothing in it
// has been saved; AvailableSheets lets the caller re-parse a different tab
// if the one picked by default is not the trial balance.
type OpeningBalanceWorkbookPreview struct {
	SheetUsed       string                      `json:"sheet_used"`
	AvailableSheets []string                    `json:"available_sheets"`
	Rows            []OpeningBalanceWorkbookRow `json:"rows"`
	TotalDebit      float64                     `json:"total_debit"`
	TotalCredit     float64                     `json:"total_credit"`
	Balanced        bool                        `json:"balanced"`
	UnmatchedCount  int                         `json:"unmatched_count"`
}

// ParseOpeningBalanceWorkbook reads an uploaded workbook into a batch
// preview. sheetName picks a tab; blank, or a name the workbook does not
// have, falls back to its first sheet.
func ParseOpeningBalanceWorkbook(reader io.Reader, sheetName string) (*OpeningBalanceWorkbookPreview, error) {
	book, err := excelize.OpenReader(reader)
	if err != nil {
		return nil, BadRequest("The file could not be read as an Excel workbook")
	}
	defer book.Close()

	sheets := book.GetSheetList()
	if len(sheets) == 0 {
		return nil, BadRequest("The workbook has no sheets")
	}
	sheet := strings.TrimSpace(sheetName)
	if !slices.Contains(sheets, sheet) {
		sheet = sheets[0]
	}

	grid, err := book.GetRows(sheet)
	if err != nil {
		return nil, BadRequest("Could not read the sheet \"" + sheet + "\"")
	}

	labelCol, debitCol, creditCol, headerRow := findOpeningBalanceHeader(grid)
	if headerRow < 0 {
		return nil, BadRequest("Could not find a header row with Account, DR/Debit and CR/Credit columns on \"" +
			sheet + "\". Pick a different sheet, or add those headings.")
	}

	accountsByName, err := activeLedgerAccountsByName()
	if err != nil {
		return nil, err
	}
	custodians, err := activeCustodians()
	if err != nil {
		return nil, err
	}
	classes, err := activeAssetClasses()
	if err != nil {
		return nil, err
	}

	var rows []OpeningBalanceWorkbookRow
	var totalDebit, totalCredit float64
	for i := headerRow + 1; i < len(grid); i++ {
		line := grid[i]
		label := strings.TrimSpace(cellAt(line, labelCol))
		debit := parseWorkbookAmount(cellAt(line, debitCol))
		credit := parseWorkbookAmount(cellAt(line, creditCol))
		// A blank label with a figure is a subtotal or a grand total, not a
		// balance of its own — Rayan's own sheet carries exactly one such
		// row, its column total.
		if label == "" || (debit == 0 && credit == 0) {
			continue
		}
		if debit != 0 {
			row := guessOpeningBalanceLine(label, accountsByName, custodians, classes)
			row.RowLabel, row.Debit = label, round2(debit)
			rows = append(rows, row)
			totalDebit = round2(totalDebit + row.Debit)
		}
		if credit != 0 {
			row := guessOpeningBalanceLine(label, accountsByName, custodians, classes)
			row.RowLabel, row.Credit = label, round2(credit)
			rows = append(rows, row)
			totalCredit = round2(totalCredit + row.Credit)
		}
	}

	unmatched := 0
	for _, row := range rows {
		if !row.Matched {
			unmatched++
		}
	}

	return &OpeningBalanceWorkbookPreview{
		SheetUsed:       sheet,
		AvailableSheets: sheets,
		Rows:            rows,
		TotalDebit:      totalDebit,
		TotalCredit:     totalCredit,
		Balanced:        totalDebit == totalCredit,
		UnmatchedCount:  unmatched,
	}, nil
}

// findOpeningBalanceHeader looks across the sheet's first fifteen rows for
// one carrying all three headings — Account (or a synonym), DR/Debit and
// CR/Credit — in any column order, and reports where each one landed.
func findOpeningBalanceHeader(grid [][]string) (labelCol, debitCol, creditCol, headerRow int) {
	limit := min(len(grid), 15)
	for r := range limit {
		label, debit, credit := -1, -1, -1
		for c, cell := range grid[r] {
			switch strings.ToLower(strings.TrimSpace(cell)) {
			case "account", "description", "particulars", "account name":
				label = c
			case "dr", "debit":
				debit = c
			case "cr", "credit":
				credit = c
			}
		}
		if label >= 0 && debit >= 0 && credit >= 0 {
			return label, debit, credit, r
		}
	}
	return -1, -1, -1, -1
}

func cellAt(row []string, col int) string {
	if col < 0 || col >= len(row) {
		return ""
	}
	return row[col]
}

// parseWorkbookAmount reads a cell as a positive figure — blank, a bare
// dash, or anything that is not a number reads as zero, and a figure given
// in parentheses (an accountant's own negative) is read as positive, since
// the side it belongs on is which column it was found in, never the sign.
func parseWorkbookAmount(raw string) float64 {
	value := strings.TrimSpace(raw)
	if value == "" || value == "-" || value == "–" {
		return 0
	}
	value = strings.ReplaceAll(value, ",", "")
	for _, prefix := range []string{"KES", "USD", "GBP", "EUR"} {
		value = strings.TrimSpace(strings.TrimPrefix(value, prefix))
	}
	if strings.HasPrefix(value, "(") && strings.HasSuffix(value, ")") {
		value = strings.TrimSuffix(strings.TrimPrefix(value, "("), ")")
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return 0
	}
	if parsed < 0 {
		parsed = -parsed
	}
	return parsed
}

// guessOpeningBalanceLine resolves one row's label the same order of
// priority resolveOpeningBalanceLineAccount's own kinds carry: the client's
// own trust funds first (checked by phrase alone, never by name match,
// since two different clients' trust-funds accounts could otherwise be
// confused for one another), then an exact hit on the chart of accounts,
// then an asset class, then a custodian's cash account.
func guessOpeningBalanceLine(label string, accountsByName map[string]models.LedgerAccount,
	custodians []models.Custodian, classes []models.AssetClass) OpeningBalanceWorkbookRow {
	lower := strings.ToLower(label)

	if strings.Contains(lower, "client trust fund") {
		return OpeningBalanceWorkbookRow{
			Kind: models.OpeningBalanceLineClientFunds, Matched: true,
			AccountName: "Client Trust Funds — provisioned automatically for this client",
		}
	}

	if account, ok := accountsByName[strings.TrimSpace(lower)]; ok {
		return OpeningBalanceWorkbookRow{
			Kind: models.OpeningBalanceLineGeneric, Matched: true,
			AccountCode: account.Code, AccountName: account.Name,
		}
	}

	custodian := matchCustodian(lower, custodians)

	if class, ok := matchAssetClass(lower, classes); ok {
		row := OpeningBalanceWorkbookRow{
			Kind: models.OpeningBalanceLineAsset, Matched: true,
			AssetClassCode: class.Code, AccountName: class.Name, Currency: "KES",
		}
		if currency := detectCurrency(lower); currency != "" {
			row.Currency = currency
		}
		if custodian != nil {
			row.CustodianID, row.Custodian = custodian.ID, custodian.Name
		}
		return row
	}

	if custodian != nil && (strings.Contains(lower, "cash") || strings.Contains(lower, "custody")) {
		return OpeningBalanceWorkbookRow{
			Kind: models.OpeningBalanceLineCustodyCash, Matched: true,
			CustodianID: custodian.ID, Custodian: custodian.Name,
			Currency: detectCurrency(lower),
		}
	}

	return OpeningBalanceWorkbookRow{Matched: false}
}

func matchCustodian(lower string, custodians []models.Custodian) *models.Custodian {
	for i := range custodians {
		if strings.Contains(lower, strings.ToLower(custodians[i].Name)) {
			return &custodians[i]
		}
	}
	return nil
}

// matchAssetClass checks the label against every registered class's own
// name first — the general case, true of any asset class this firm adds —
// then falls back to the same keyword families isFixedDepositClass and
// isPrivateFinancingClass already use to resolve a live order, since a
// placement bank's own label ("Wakala Fixed Deposit — Absa") rarely spells
// a class's exact registered name.
func matchAssetClass(lower string, classes []models.AssetClass) (models.AssetClass, bool) {
	for _, class := range classes {
		if strings.Contains(lower, strings.ToLower(class.Name)) {
			return class, true
		}
	}
	if isFixedDepositClass(lower) {
		for _, class := range classes {
			if isFixedDepositClass(class.Name) {
				return class, true
			}
		}
	}
	if isPrivateFinancingClass(lower) {
		for _, class := range classes {
			if isPrivateFinancingClass(class.Name) {
				return class, true
			}
		}
	}
	return models.AssetClass{}, false
}

func detectCurrency(lower string) string {
	for _, currency := range []string{"usd", "kes", "gbp", "eur"} {
		if strings.Contains(lower, currency) {
			return strings.ToUpper(currency)
		}
	}
	return ""
}

func activeLedgerAccountsByName() (map[string]models.LedgerAccount, error) {
	var rows []models.LedgerAccount
	if err := DB.Where("is_active = ?", true).Find(&rows).Error; err != nil {
		return nil, err
	}
	byName := make(map[string]models.LedgerAccount, len(rows))
	for _, row := range rows {
		byName[strings.ToLower(strings.TrimSpace(row.Name))] = row
	}
	return byName, nil
}

func activeCustodians() ([]models.Custodian, error) {
	var rows []models.Custodian
	if err := DB.Where("active = ?", true).Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func activeAssetClasses() ([]models.AssetClass, error) {
	var rows []models.AssetClass
	if err := DB.Where("active = ?", true).Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}
