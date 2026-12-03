package handlers

import (
	"net/http"

	"github.com/xuri/excelize/v2"
)

// A downloadable example of the one shape ParseOpeningBalanceWorkbook
// actually reads — see services/opening_balance_import.go's own
// findOpeningBalanceHeader: an "Account" column (or Description/Particulars/
// Account Name), a "DR" column and a "CR" column, found anywhere in the
// sheet's first fifteen rows, in any order. The example rows below use
// phrasing guessOpeningBalanceLine (same file) already knows how to match to
// a real ledger account, so downloading this, filling it in, and reading it
// back through "Read workbook" on the Opening Balance screen round-trips
// cleanly with zero unmatched lines.

const openingBalanceTemplateSheet = "Opening Balance"

// OpeningBalanceTemplateHandler GET /api/accounting/opening-balance-batches/template.xlsx
func OpeningBalanceTemplateHandler(w http.ResponseWriter, r *http.Request) {
	book, err := buildOpeningBalanceTemplate()
	if err != nil {
		writeError(w, err)
		return
	}
	defer book.Close()

	w.Header().Set("Content-Type",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", `attachment; filename="opening-balance-template.xlsx"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if err := book.Write(w); err != nil {
		// The header is already out, so there is nowhere to put an error but
		// the log; a truncated download is what the caller will see.
		return
	}
}

func buildOpeningBalanceTemplate() (*excelize.File, error) {
	book := excelize.NewFile()
	index, err := book.NewSheet(openingBalanceTemplateSheet)
	if err != nil {
		book.Close()
		return nil, err
	}
	book.SetActiveSheet(index)
	book.DeleteSheet("Sheet1")

	boldStyle, err := book.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}})
	if err != nil {
		book.Close()
		return nil, err
	}
	// An explicit custom format, not a built-in NumFmt id: ParseOpeningBalanceWorkbook
	// reads a cell's own formatted display string (excelize.GetRows), not its
	// raw value, so a format with no decimal places would silently round
	// every amount to a whole number before the parser ever sees it — and
	// round differently on different rows, breaking the very balance this
	// template exists to demonstrate.
	moneyFmt := "#,##0.00"
	moneyStyle, err := book.NewStyle(&excelize.Style{CustomNumFmt: &moneyFmt})
	if err != nil {
		book.Close()
		return nil, err
	}
	noteStyle, err := book.NewStyle(&excelize.Style{Font: &excelize.Font{Italic: true, Color: "808080"}})
	if err != nil {
		book.Close()
		return nil, err
	}

	set := func(cell string, value any) {
		if err != nil {
			return
		}
		err = book.SetCellValue(openingBalanceTemplateSheet, cell, value)
	}
	formula := func(cell string, expr string) {
		if err != nil {
			return
		}
		err = book.SetCellFormula(openingBalanceTemplateSheet, cell, expr)
	}
	style := func(cell string, s int) {
		if err != nil {
			return
		}
		err = book.SetCellStyle(openingBalanceTemplateSheet, cell, cell, s)
	}

	set("A1", "A client's historical position as of one date — one line per account, in whichever")
	set("A2", "currency it was actually held in. Replace the example rows below with the client's own;")
	set("A3", "add or remove rows as needed. Debits must total the same as credits before this can be")
	set("A4", "saved — see the Total row at the foot of the sheet, which updates as you type.")
	for row := 1; row <= 4; row++ {
		cell, _ := excelize.CoordinatesToCellName(1, row)
		style(cell, noteStyle)
	}

	headerRow := 6
	set("A5", "") // keep a blank separator row above the header
	set("A6", "Account")
	set("B6", "DR")
	set("C6", "CR")
	for _, col := range []string{"A6", "B6", "C6"} {
		style(col, boldStyle)
	}

	type exampleRow struct {
		account       string
		debit, credit float64
	}
	examples := []exampleRow{
		{"Wakala Fixed Deposit — Absa", 1000000, 0},
		{"Absa Custody Account — USD", 10710.53, 0},
		{"Accrued Income", 16408.80, 0},
		{"Custody Fee Payable", 0, 634.98},
		{"Final Withholding Tax Payable — KRA", 0, 5791.34},
		{"Fund Management Fee Payable", 0, 3863.44},
		{"Client Trust Funds — <Client Name>", 0, 1016829.57},
	}

	row := headerRow + 1
	for _, example := range examples {
		set(cellRef(1, row), example.account)
		if example.debit > 0 {
			set(cellRef(2, row), example.debit)
			style(cellRef(2, row), moneyStyle)
		}
		if example.credit > 0 {
			set(cellRef(3, row), example.credit)
			style(cellRef(3, row), moneyStyle)
		}
		row++
	}

	totalRow := row
	set(cellRef(1, totalRow), "Total")
	style(cellRef(1, totalRow), boldStyle)
	debitRange := cellRef(2, headerRow+1) + ":" + cellRef(2, totalRow-1)
	creditRange := cellRef(3, headerRow+1) + ":" + cellRef(3, totalRow-1)
	formula(cellRef(2, totalRow), "SUM("+debitRange+")")
	formula(cellRef(3, totalRow), "SUM("+creditRange+")")
	style(cellRef(2, totalRow), moneyStyle)
	style(cellRef(3, totalRow), moneyStyle)
	if err != nil {
		book.Close()
		return nil, err
	}

	book.SetColWidth(openingBalanceTemplateSheet, "A", "A", 42)
	book.SetColWidth(openingBalanceTemplateSheet, "B", "C", 16)
	return book, nil
}

func cellRef(col, row int) string {
	name, _ := excelize.CoordinatesToCellName(col, row)
	return name
}
