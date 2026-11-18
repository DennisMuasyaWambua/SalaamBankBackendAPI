package handlers

import (
	"fmt"
	"net/http"
	"strings"

	"fundmanagementbackend/internal/branding"
	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
	"github.com/xuri/excelize/v2"
)

// The holdings report as a workbook, laid out the way the custodian extract
// prints it: region, then asset class, then the securities, each block closed
// by its subtotal. The figures are written as numbers rather than text, so the
// sheet can be summed and charted rather than only read.

const holdingsSheet = "Holdings"

// holdingsColumns is the report's own column order. The profit columns are
// named for what a Shariah-compliant holding earns; nothing here is interest.
var holdingsColumns = []struct {
	header string
	width  float64
}{
	{"Client", 28},
	{"Security Code", 16},
	{"Security Name", 34},
	{"Instrument", 11},
	{"Asset Class", 22},
	{"Counterparty", 24},
	{"Maturity Date", 14},
	{"Profit Rate %", 13},
	{"Holding", 16},
	{"Market Price", 13},
	{"Market Value", 16},
	{"Book Value", 16},
	{"Accrued Profit", 15},
	{"Average Cost", 13},
	{"Currency", 9},
	{"Exch Rate", 11},
	{"% Mkt Val", 11},
	{"% Mkt Val (stated)", 15},
	{"% by Class", 11},
}

// FundHoldingsExcelHandler GET /api/funds/{fundID}/holdings.xlsx
func FundHoldingsExcelHandler(w http.ResponseWriter, r *http.Request) {
	report, err := services.FundHoldings(chi.URLParam(r, "fundID"), r.URL.Query().Get("valuation_date"))
	if err != nil {
		writeError(w, err)
		return
	}

	book, err := BuildHoldingsWorkbook(report)
	if err != nil {
		writeError(w, err)
		return
	}
	defer book.Close()

	name := fmt.Sprintf("holdings-%s-%s.xlsx", strings.ToLower(report.FundCode), report.ValuationDate)
	w.Header().Set("Content-Type",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if err := book.Write(w); err != nil {
		// The header is already out, so there is nowhere to put an error but
		// the log; a truncated download is what the caller will see.
		return
	}
}

// BuildHoldingsWorkbook lays the report out as a workbook, on the firm's
// letterhead. Separate from the handler so the sheet can be built and read
// without a request.
func BuildHoldingsWorkbook(report *services.FundHoldingsReport) (*excelize.File, error) {
	book := excelize.NewFile()
	index, err := book.NewSheet(holdingsSheet)
	if err != nil {
		book.Close()
		return nil, err
	}
	book.SetActiveSheet(index)
	book.DeleteSheet("Sheet1")

	styles, err := newHoldingStyles(book)
	if err != nil {
		book.Close()
		return nil, err
	}

	if err := writeLetterhead(book); err != nil {
		book.Close()
		return nil, err
	}

	headerRow := writeHoldingsHeader(book, report, styles)
	row := writeHoldingsBody(book, report, styles, headerRow+1)
	row = writeHoldingsTotals(book, report, styles, row)
	if err := writeSheetFooter(book, styles, row); err != nil {
		book.Close()
		return nil, err
	}

	for i, column := range holdingsColumns {
		name, _ := excelize.ColumnNumberToName(i + 1)
		book.SetColWidth(holdingsSheet, name, name, column.width)
	}
	// The security stays in view while the columns to its right are read.
	body, _ := excelize.CoordinatesToCellName(4, headerRow+1)
	book.SetPanes(holdingsSheet, &excelize.Panes{
		Freeze: true, Split: false, XSplit: 3, YSplit: headerRow,
		TopLeftCell: body, ActivePane: "bottomRight",
	})
	return book, nil
}

// letterheadRows is how many rows the mark is given at the top of the sheet.
// The rows are set to a height that matches the image drawn across the first
// columns, so nothing is written under it.
const letterheadRows = 7

// writeLetterhead puts the firm's mark above the report — the mark alone.
// Where the firm is registered and how to reach it goes to the foot of the
// sheet instead, in writeSheetFooter.
func writeLetterhead(book *excelize.File) error {
	for row := 1; row <= letterheadRows; row++ {
		if err := book.SetRowHeight(holdingsSheet, row, 15); err != nil {
			return err
		}
	}
	scale := 0.62
	return book.AddPictureFromBytes(holdingsSheet, "A1", &excelize.Picture{
		Extension: ".png",
		File:      branding.Logo,
		Format: &excelize.GraphicOptions{
			ScaleX:          scale,
			ScaleY:          scale,
			OffsetX:         4,
			OffsetY:         4,
			LockAspectRatio: true,
			Positioning:     "oneCell",
		},
	})
}

// writeSheetFooter closes the sheet with the firm's particulars, and sets the
// same lines as the printed page footer so they carry onto every page rather
// than appearing once at the end of the last one.
func writeSheetFooter(book *excelize.File, styles holdingStyles, row int) error {
	row++ // a blank row between the totals and the footer
	for _, line := range []struct {
		text  string
		style int
	}{
		{branding.AddressLine(), styles.subtitle},
		{branding.ContactLine(), styles.meta},
	} {
		cell, _ := excelize.CoordinatesToCellName(1, row)
		last, _ := excelize.CoordinatesToCellName(len(holdingsColumns), row)
		if err := book.SetCellValue(holdingsSheet, cell, line.text); err != nil {
			return err
		}
		if err := book.SetCellStyle(holdingsSheet, cell, last, line.style); err != nil {
			return err
		}
		row++
	}

	return book.SetHeaderFooter(holdingsSheet, &excelize.HeaderFooterOptions{
		OddFooter: "&C&\"Helvetica,Bold\"&8" + branding.AddressLine() +
			"\n&\"Helvetica,Regular\"&8" + branding.ContactLine() +
			"\n&8Page &P of &N",
	})
}

// holdingStyles are the few formats the sheet uses, made once.
type holdingStyles struct {
	title, subtitle, meta    int
	header, group            int
	text, money, rate, price int
	percent, date            int
	subtotal, subtotalMoney  int
	grand, grandMoney        int
}

func newHoldingStyles(book *excelize.File) (holdingStyles, error) {
	var styles holdingStyles
	var err error

	define := func(target *int, style *excelize.Style) {
		if err != nil {
			return
		}
		*target, err = book.NewStyle(style)
	}

	bold := &excelize.Font{Bold: true}
	shaded := &excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"EFF3F2"}}
	ruled := &excelize.Border{Type: "top", Color: "9BB0AB", Style: 1}

	define(&styles.title, &excelize.Style{Font: &excelize.Font{Bold: true, Size: 14, Color: "1B2A5B"}})
	define(&styles.subtitle, &excelize.Style{Font: &excelize.Font{Bold: true, Size: 11, Color: "2E68A9"}})
	define(&styles.meta, &excelize.Style{Font: &excelize.Font{Color: "5A6B67"}})
	define(&styles.header, &excelize.Style{
		Font:      &excelize.Font{Bold: true, Color: "FFFFFF"},
		Fill:      excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"1F4E45"}},
		Alignment: &excelize.Alignment{WrapText: true, Vertical: "center"},
	})
	define(&styles.group, &excelize.Style{Font: bold, Fill: *shaded})

	define(&styles.text, &excelize.Style{})
	define(&styles.money, &excelize.Style{CustomNumFmt: strptr("#,##0.00")})
	define(&styles.rate, &excelize.Style{CustomNumFmt: strptr("0.0000\"%\"")})
	define(&styles.price, &excelize.Style{CustomNumFmt: strptr("#,##0.0000")})
	define(&styles.percent, &excelize.Style{CustomNumFmt: strptr("0.00\"%\"")})
	define(&styles.date, &excelize.Style{CustomNumFmt: strptr("yyyy-mm-dd")})

	define(&styles.subtotal, &excelize.Style{Font: bold, Border: []excelize.Border{*ruled}})
	define(&styles.subtotalMoney, &excelize.Style{
		Font: bold, Border: []excelize.Border{*ruled}, CustomNumFmt: strptr("#,##0.00"),
	})
	define(&styles.grand, &excelize.Style{Font: bold, Fill: *shaded, Border: []excelize.Border{*ruled}})
	define(&styles.grandMoney, &excelize.Style{
		Font: bold, Fill: *shaded, Border: []excelize.Border{*ruled}, CustomNumFmt: strptr("#,##0.00"),
	})
	return styles, err
}

func strptr(v string) *string { return &v }

// statedShare renders a share the statement printed, or nothing where it did
// not print one — a blank cell says "not stated", a zero would say "none".
func statedShare(pct *float64) any {
	if pct == nil {
		return ""
	}
	return *pct
}

// titleWord renders a single upper-case word for a reader: DOMESTIC, Domestic.
func titleWord(value string) string {
	if value == "" {
		return ""
	}
	lower := strings.ToLower(value)
	return strings.ToUpper(lower[:1]) + lower[1:]
}

// writeHoldingsHeader writes the title block under the letterhead and the
// column headers, and returns the row the column headers sit on.
func writeHoldingsHeader(book *excelize.File, report *services.FundHoldingsReport, styles holdingStyles) int {
	set := func(row int, value any, style int) {
		cell, _ := excelize.CoordinatesToCellName(1, row)
		book.SetCellValue(holdingsSheet, cell, value)
		book.SetCellStyle(holdingsSheet, cell, cell, style)
	}

	row := letterheadRows + 2
	set(row, "INTERNAL PORTFOLIO HOLDINGS REPORT", styles.title)
	set(row+1, fmt.Sprintf("Valuation Date — %s", report.ValuationDate), styles.subtitle)
	set(row+2, fmt.Sprintf("Portfolio Name: %s (%s)", report.FundName, report.FundCode), styles.meta)
	set(row+3, fmt.Sprintf("Currency: %s", report.Currency), styles.meta)
	set(row+4, fmt.Sprintf("Valuation %s · generated %s",
		strings.ToLower(report.Status), report.GeneratedAt), styles.meta)
	row += 5
	if len(report.Warnings) > 0 {
		set(row, "Outside its band: "+strings.Join(report.Warnings, " · "), styles.meta)
		row++
	}

	headerRow := row + 1
	for i, column := range holdingsColumns {
		cell, _ := excelize.CoordinatesToCellName(i+1, headerRow)
		book.SetCellValue(holdingsSheet, cell, column.header)
		book.SetCellStyle(holdingsSheet, cell, cell, styles.header)
	}
	book.SetRowHeight(holdingsSheet, headerRow, 30)
	return headerRow
}

// writeHoldingsBody writes each region, its classes and their holdings, with
// a subtotal closing every block. It returns the next free row.
func writeHoldingsBody(book *excelize.File, report *services.FundHoldingsReport,
	styles holdingStyles, row int) int {

	for _, region := range report.Regions {
		label := titleWord(region.Region)
		writeGroupRow(book, styles, row, label)
		row++

		for _, class := range region.Classes {
			writeGroupRow(book, styles, row, "   "+class.AssetClassName)
			row++

			for _, holding := range class.Holdings {
				writeHoldingRow(book, styles, row, holding)
				row++
			}

			writeSubtotalRow(book, styles, row,
				fmt.Sprintf("Total for class — %s", class.AssetClassName),
				class.MarketValue, class.BookValue, class.AccruedProfit, class.PctOfTotal, 100)
			row++
		}

		writeSubtotalRow(book, styles, row, "Total for "+label,
			region.MarketValue, region.BookValue, region.AccruedProfit, region.PctOfTotal, 0)
		row++
	}
	return row
}

func writeGroupRow(book *excelize.File, styles holdingStyles, row int, label string) {
	first, _ := excelize.CoordinatesToCellName(1, row)
	last, _ := excelize.CoordinatesToCellName(len(holdingsColumns), row)
	book.SetCellValue(holdingsSheet, first, label)
	book.SetCellStyle(holdingsSheet, first, last, styles.group)
}

func writeHoldingRow(book *excelize.File, styles holdingStyles, row int, holding services.HoldingRow) {
	maturity := ""
	if holding.MaturityDate != nil {
		maturity = *holding.MaturityDate
	}

	cells := []struct {
		value any
		style int
	}{
		{holding.ClientName, styles.text},
		{holding.SecurityCode, styles.text},
		{holding.SecurityName, styles.text},
		{holding.InstrumentType, styles.text},
		{holding.AssetClassName, styles.text},
		{holding.Counterparty, styles.text},
		{maturity, styles.date},
		{holding.ProfitRatePct, styles.rate},
		{holding.Holding, styles.money},
		{holding.MarketPrice, styles.price},
		{holding.MarketValueBase, styles.money},
		{holding.BookValue * holding.ExchangeRate, styles.money},
		{holding.AccruedProfit * holding.ExchangeRate, styles.money},
		{holding.AverageCost, styles.price},
		{holding.Currency, styles.text},
		{holding.ExchangeRate, styles.price},
		{holding.PctOfMarketValue, styles.percent},
		{statedShare(holding.StatedPctOfMarketValue), styles.percent},
		{holding.PctByClass, styles.percent},
	}
	for i, cell := range cells {
		name, _ := excelize.CoordinatesToCellName(i+1, row)
		book.SetCellValue(holdingsSheet, name, cell.value)
		book.SetCellStyle(holdingsSheet, name, name, cell.style)
	}
}

// writeSubtotalRow closes a block. byClass is the share within the class,
// which is 100% on a class subtotal and meaningless on a region one.
func writeSubtotalRow(book *excelize.File, styles holdingStyles, row int, label string,
	market, bookValue, accrued, pctOfTotal, byClass float64) {

	first, _ := excelize.CoordinatesToCellName(1, row)
	last, _ := excelize.CoordinatesToCellName(len(holdingsColumns), row)
	book.SetCellStyle(holdingsSheet, first, last, styles.subtotal)
	book.SetCellValue(holdingsSheet, first, label)

	money := map[int]float64{11: market, 12: bookValue, 13: accrued}
	for column, value := range money {
		name, _ := excelize.CoordinatesToCellName(column, row)
		book.SetCellValue(holdingsSheet, name, value)
		book.SetCellStyle(holdingsSheet, name, name, styles.subtotalMoney)
	}
	share, _ := excelize.CoordinatesToCellName(17, row)
	book.SetCellValue(holdingsSheet, share, pctOfTotal)
	book.SetCellStyle(holdingsSheet, share, share, styles.percent)
	if byClass > 0 {
		within, _ := excelize.CoordinatesToCellName(19, row)
		book.SetCellValue(holdingsSheet, within, byClass)
		book.SetCellStyle(holdingsSheet, within, within, styles.percent)
	}
}

// writeHoldingsTotals closes the sheet the way the report closes: the fund's
// own total, what is unsettled, and the two together.
// writeHoldingsTotals closes the figures and returns the row after the last
// one it wrote, so the footer knows where the report ends.
func writeHoldingsTotals(book *excelize.File, report *services.FundHoldingsReport,
	styles holdingStyles, row int) int {

	line := func(label string, market, bookValue, accrued float64, share bool) {
		first, _ := excelize.CoordinatesToCellName(1, row)
		last, _ := excelize.CoordinatesToCellName(len(holdingsColumns), row)
		book.SetCellStyle(holdingsSheet, first, last, styles.grand)
		book.SetCellValue(holdingsSheet, first, label)

		for column, value := range map[int]float64{11: market, 12: bookValue, 13: accrued} {
			if value == 0 && column != 11 {
				continue
			}
			name, _ := excelize.CoordinatesToCellName(column, row)
			book.SetCellValue(holdingsSheet, name, value)
			book.SetCellStyle(holdingsSheet, name, name, styles.grandMoney)
		}
		if share {
			name, _ := excelize.CoordinatesToCellName(17, row)
			book.SetCellValue(holdingsSheet, name, 100.0)
			book.SetCellStyle(holdingsSheet, name, name, styles.percent)
		}
		row++
	}

	line("Total for "+report.FundName,
		report.TotalMarketValue, report.TotalBookValue, report.TotalAccruedProfit, true)
	line("Unsettled creations and liquidations",
		report.UnsettledCreationsLiquidations, 0, 0, false)
	line("TOTAL ASSETS", report.TotalAssets, 0, 0, false)
	return row
}
