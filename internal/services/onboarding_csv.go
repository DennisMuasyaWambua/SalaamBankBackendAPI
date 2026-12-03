package services

import (
	"encoding/csv"
	"io"
	"strconv"
	"strings"
)

// CSV parsing for the four onboarding files. Each reads its header row by
// name, not position, so a reordered column still works and a missing
// required one surfaces as a validation error rather than a misread value.

func readCSVRows(reader io.Reader) ([]map[string]string, error) {
	csvReader := csv.NewReader(reader)
	csvReader.FieldsPerRecord = -1
	csvReader.TrimLeadingSpace = true
	records, err := csvReader.ReadAll()
	if err != nil {
		return nil, BadRequest("Could not read this CSV file: " + err.Error())
	}
	if len(records) == 0 {
		return nil, nil
	}
	header := make([]string, len(records[0]))
	for i, cell := range records[0] {
		header[i] = strings.ToLower(strings.TrimSpace(cell))
	}
	rows := make([]map[string]string, 0, len(records)-1)
	for _, record := range records[1:] {
		if isBlankCSVRow(record) {
			continue
		}
		row := make(map[string]string, len(header))
		for i, cell := range record {
			if i >= len(header) {
				break
			}
			row[header[i]] = strings.TrimSpace(cell)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func isBlankCSVRow(record []string) bool {
	for _, cell := range record {
		if strings.TrimSpace(cell) != "" {
			return false
		}
	}
	return true
}

func csvFloat(row map[string]string, key string) float64 {
	value, err := strconv.ParseFloat(strings.ReplaceAll(row[key], ",", ""), 64)
	if err != nil {
		return 0
	}
	return value
}

func csvInt(row map[string]string, key string) int {
	value, err := strconv.Atoi(strings.TrimSpace(row[key]))
	if err != nil {
		return 0
	}
	return value
}

func csvBool(row map[string]string, key string) bool {
	switch strings.ToLower(strings.TrimSpace(row[key])) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

// ParseHoldingsCSV reads holdings.csv.
func ParseHoldingsCSV(reader io.Reader) ([]OnboardingHoldingInput, error) {
	rows, err := readCSVRows(reader)
	if err != nil {
		return nil, err
	}
	holdings := make([]OnboardingHoldingInput, 0, len(rows))
	for _, row := range rows {
		holdings = append(holdings, OnboardingHoldingInput{
			HoldingID: row["holding_id"], AssetClass: row["asset_class"], CustodyAccount: row["custody_account"],
			Currency: row["currency"], Counterparty: row["counterparty"], FaceAmount: csvFloat(row, "face_amount"),
			Nominal: csvFloat(row, "nominal"), ProfitRate: csvFloat(row, "profit_rate"), DayBasis: csvInt(row, "day_basis"),
			StartDate: row["start_date"], MaturityDate: row["maturity_date"], MonthlyRent: csvFloat(row, "monthly_rent"),
			ShariahCertRef: row["shariah_cert_ref"], ExternalRef: row["external_ref"], Description: row["description"],
			IsPlaceholder: csvBool(row, "is_placeholder"),
		})
	}
	return holdings, nil
}

// ParseLinesCSV reads lines.csv.
func ParseLinesCSV(reader io.Reader) ([]LineInput, error) {
	rows, err := readCSVRows(reader)
	if err != nil {
		return nil, err
	}
	lines := make([]LineInput, 0, len(rows))
	for _, row := range rows {
		lines = append(lines, LineInput{
			AccountCode: row["account_code"], HoldingID: row["holding_id"], Currency: row["currency"],
			Debit: csvFloat(row, "debit"), Credit: csvFloat(row, "credit"), Description: row["description"],
		})
	}
	return lines, nil
}

// ParseCustodianBalancesCSV reads custodian_balances.csv.
func ParseCustodianBalancesCSV(reader io.Reader) ([]CustodianBalanceInput, error) {
	rows, err := readCSVRows(reader)
	if err != nil {
		return nil, err
	}
	balances := make([]CustodianBalanceInput, 0, len(rows))
	for _, row := range rows {
		balances = append(balances, CustodianBalanceInput{
			CustodyAccount: row["custody_account"], AsOf: row["as_of"], Balance: csvFloat(row, "balance"),
			StatementRef: row["statement_ref"],
		})
	}
	return balances, nil
}

// ParseCustodianPositionsCSV reads custodian_positions.csv.
func ParseCustodianPositionsCSV(reader io.Reader) ([]CustodianPositionInput, error) {
	rows, err := readCSVRows(reader)
	if err != nil {
		return nil, err
	}
	positions := make([]CustodianPositionInput, 0, len(rows))
	for _, row := range rows {
		positions = append(positions, CustodianPositionInput{
			HoldingID: row["holding_id"], AsOf: row["as_of"], Amount: csvFloat(row, "amount"),
			StatementRef: row["statement_ref"],
		})
	}
	return positions, nil
}

// --- Downloadable templates, straight from the spec's own worked example ---

const (
	holdingsCSVTemplate = "holding_id,asset_class,custody_account,currency,counterparty,face_amount,nominal,profit_rate,day_basis,start_date,maturity_date,monthly_rent,shariah_cert_ref,external_ref,description,is_placeholder\n" +
		"FD-R-03,WAKALA,1220,USD,Absa Bank Kenya PLC,1000000.00,,0.0425,365,2026-01-01,2026-08-14,,SSB/<REF>,<BANK REF>,Wakala fixed deposit,0\n"

	// <CLIENT TRUST ACCOUNT> is a placeholder on purpose — the account a
	// client's own capital posts to is provisioned per client (see
	// clientFundsAccount) and has no fixed code; replace it with whichever
	// one this client's own batch resolves to. The rest of this example
	// balances exactly as given, both overall and A = B, so round-tripping
	// it unchanged (once that one cell is filled in) validates clean.
	linesCSVTemplate = "account_code,holding_id,currency,debit,credit,description\n" +
		"1220,FD-R-03,USD,1000000.00,,Wakala deposit\n" +
		"1310,FD-R-03,USD,0.00,,Accrued profit to cutover\n" +
		"1140,,USD,10710.53,,Bank balance\n" +
		"2310,,USD,,10453.08,Payables\n" +
		"<CLIENT TRUST ACCOUNT>,,USD,,1000257.45,Initial investment\n"

	custodianBalancesCSVTemplate = "custody_account,as_of,balance,statement_ref\n" +
		"1140,2026-01-31,10710.53,<STATEMENT REF>\n"

	custodianPositionsCSVTemplate = "holding_id,as_of,amount,statement_ref\n" +
		"FD-R-03,2026-01-31,1000000.00,<STATEMENT REF>\n"
)

// OnboardingTemplate returns the one named CSV template's content, or false
// if name is not one of the four files.
func OnboardingTemplate(name string) (string, bool) {
	switch name {
	case "holdings":
		return holdingsCSVTemplate, true
	case "lines":
		return linesCSVTemplate, true
	case "custodian_balances":
		return custodianBalancesCSVTemplate, true
	case "custodian_positions":
		return custodianPositionsCSVTemplate, true
	default:
		return "", false
	}
}
