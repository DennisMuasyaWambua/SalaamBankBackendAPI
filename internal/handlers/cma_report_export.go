package handlers

import (
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/services"

	"github.com/xuri/excelize/v2"
)

// The CMA report as a workbook, laid out the same way the firm's own RBCA
// template is: FINANCIAL STATEMENTS & OTHER DISCLOSURES, the three lettered
// sections, a current period column beside the prior one, and the Finance
// Manager / approver sign-off block.

const cmaSheet = "RBCA"

type cmaStyles struct {
	title, sectionHeader, dateHeader, label, group, amount, total int
}

func newCMAStyles(book *excelize.File) (cmaStyles, error) {
	var styles cmaStyles
	var err error
	define := func(target *int, style *excelize.Style) {
		if err != nil {
			return
		}
		*target, err = book.NewStyle(style)
	}

	bold := &excelize.Font{Bold: true}
	numFmt := "#,##0.00;(#,##0.00)"

	define(&styles.title, &excelize.Style{Font: &excelize.Font{Bold: true, Size: 13, Color: "1B2A5B"}})
	define(&styles.sectionHeader, &excelize.Style{
		Font: &excelize.Font{Bold: true, Size: 11, Color: "FFFFFF"},
		Fill: excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"1F4E45"}},
	})
	define(&styles.dateHeader, &excelize.Style{Font: bold, Alignment: &excelize.Alignment{Horizontal: "right"}})
	define(&styles.label, &excelize.Style{})
	define(&styles.group, &excelize.Style{Font: bold})
	define(&styles.amount, &excelize.Style{CustomNumFmt: &numFmt, Alignment: &excelize.Alignment{Horizontal: "right"}})
	define(&styles.total, &excelize.Style{
		Font: bold, CustomNumFmt: &numFmt,
		Alignment: &excelize.Alignment{Horizontal: "right"},
		Border:    []excelize.Border{{Type: "top", Color: "000000", Style: 1}},
	})
	return styles, err
}

// cmaWriter positions rows down the sheet as it is told to write them, column
// by column, so the layout logic below reads top to bottom rather than
// juggling row numbers itself.
type cmaWriter struct {
	book   *excelize.File
	styles cmaStyles
	row    int
}

const (
	cmaLabelCol   = 2 // B
	cmaCurrentCol = 8 // H
	cmaPriorCol   = 9 // I
)

func (w *cmaWriter) set(col int, value any, style int) {
	cell, _ := excelize.CoordinatesToCellName(col, w.row)
	w.book.SetCellValue(cmaSheet, cell, value)
	w.book.SetCellStyle(cmaSheet, cell, cell, style)
}

func (w *cmaWriter) blank() { w.row++ }

// sectionHeader writes a lettered section's title with both period dates
// beside it, then drops one row.
func (w *cmaWriter) sectionHeader(title, currentDate, priorDate string) {
	w.set(cmaLabelCol, title, w.styles.sectionHeader)
	w.set(cmaCurrentCol, currentDate, w.styles.dateHeader)
	w.set(cmaPriorCol, priorDate, w.styles.dateHeader)
	w.row++
}

// groupLabel writes a plain bold sub-heading ("Income", "Current Assets", ...)
// with no amount beside it.
func (w *cmaWriter) groupLabel(title string) {
	w.set(cmaLabelCol, title, w.styles.group)
	w.row++
}

// line writes one labelled row. A nil amount prints blank rather than zero,
// since the two periods compared need not carry the same lines.
func (w *cmaWriter) line(label string, current, prior *float64) {
	w.set(cmaLabelCol, label, w.styles.label)
	if current != nil {
		w.set(cmaCurrentCol, *current, w.styles.amount)
	}
	if prior != nil {
		w.set(cmaPriorCol, *prior, w.styles.amount)
	}
	w.row++
}

// total writes a bold, top-ruled row — both periods always carry a figure.
func (w *cmaWriter) total(label string, current, prior float64) {
	w.set(cmaLabelCol, label, w.styles.total)
	w.set(cmaCurrentCol, current, w.styles.total)
	w.set(cmaPriorCol, prior, w.styles.total)
	w.row++
}

// labelUnion is every label either period carries for one section, current
// period's own order first, so a label the prior period dropped (or the
// current one has not yet needed) still lines up in one row rather than
// misaligning the two columns.
func labelUnion(current, prior *services.CMAReportView, section string) []string {
	seen := map[string]bool{}
	order := []string{}
	add := func(view *services.CMAReportView) {
		if view == nil {
			return
		}
		for _, line := range view.Lines {
			if line.Section == section && !seen[line.Label] {
				seen[line.Label] = true
				order = append(order, line.Label)
			}
		}
	}
	add(current)
	if prior != nil {
		for _, line := range prior.Lines {
			if line.Section == section && !seen[line.Label] {
				seen[line.Label] = true
				order = append(order, line.Label)
			}
		}
	}
	return order
}

// cmaDateLayout is how every date on the return prints: day/month/two-digit
// year and the clock time, rather than the ISO timestamp a date column reads
// back as out of Postgres ("2026-10-31T00:00:00Z").
const cmaDateLayout = "02/01/06 15:04"

// cmaFileDateLayout is the same date for the download's filename, where a
// slash cannot appear.
const cmaFileDateLayout = "02-01-06"

// CMAReportDate renders a stored period end for display. Anything that will
// not parse is passed through untouched rather than blanked — a date on a
// regulatory return is never silently dropped.
func CMAReportDate(stored, layout string) string {
	for _, parse := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if when, err := time.Parse(parse, stored); err == nil {
			return when.Format(layout)
		}
	}
	return stored
}

func amountFor(view *services.CMAReportView, section, label string) *float64 {
	if view == nil {
		return nil
	}
	for _, line := range view.Lines {
		if line.Section == section && line.Label == label {
			v := line.Amount
			return &v
		}
	}
	return nil
}

// BuildCMAReportWorkbook lays one period's view out as the firm's own RBCA
// template, current period beside prior.
func BuildCMAReportWorkbook(view *services.CMAReportView) (*excelize.File, error) {
	book := excelize.NewFile()
	index, err := book.NewSheet(cmaSheet)
	if err != nil {
		book.Close()
		return nil, err
	}
	book.SetActiveSheet(index)
	book.DeleteSheet("Sheet1")

	styles, err := newCMAStyles(book)
	if err != nil {
		book.Close()
		return nil, err
	}
	w := &cmaWriter{book: book, styles: styles, row: 5}

	w.set(cmaLabelCol, "FINANCIAL STATEMENTS & OTHER DISCLOSURES", styles.title)
	w.row += 2

	currentDate, priorDate := CMAReportDate(view.PeriodEnd, cmaDateLayout), ""
	var priorView *services.CMAReportView
	if view.Prior != nil {
		priorDate = CMAReportDate(view.Prior.PeriodEnd, cmaDateLayout)
		priorView = &services.CMAReportView{CMAReport: *view.Prior}
		if view.PriorFigures != nil {
			priorView.Figures = *view.PriorFigures
		}
	}

	section := func(label string) []string { return labelUnion(view, priorView, label) }
	cur := func(section, label string) *float64 { return amountFor(view, section, label) }
	pri := func(section, label string) *float64 { return amountFor(priorView, section, label) }

	// A) Statement of Comprehensive Income
	w.sectionHeader("A) STATEMENT OF COMPREHENSIVE INCOME", currentDate, priorDate)
	w.blank()
	w.groupLabel("Income")
	for _, label := range section(models.CMALineIncome) {
		w.line(label, cur(models.CMALineIncome, label), pri(models.CMALineIncome, label))
	}
	w.blank()
	w.total("Total Income", view.Figures.TotalIncome, priorTotal(priorView, func(f services.CMAReportFigures) float64 { return f.TotalIncome }))
	w.blank()

	w.groupLabel("Expenses")
	for _, label := range section(models.CMALineExpense) {
		w.line(label, cur(models.CMALineExpense, label), pri(models.CMALineExpense, label))
	}
	w.blank()
	w.total("Total Expenses", view.Figures.TotalExpenses, priorTotal(priorView, func(f services.CMAReportFigures) float64 { return f.TotalExpenses }))
	w.total("Net Operating Income", view.Figures.NetOperatingIncome, priorTotal(priorView, func(f services.CMAReportFigures) float64 { return f.NetOperatingIncome }))
	w.blank()

	for _, label := range section(models.CMALineBelowOperating) {
		w.line(label, cur(models.CMALineBelowOperating, label), pri(models.CMALineBelowOperating, label))
	}
	w.total("Net Income /(Loss)", view.Figures.NetIncome, priorTotal(priorView, func(f services.CMAReportFigures) float64 { return f.NetIncome }))
	w.blank()
	w.blank()

	// B) Statement of Financial Position
	w.sectionHeader("B) STATEMENT OF FINANCIAL POSITION", currentDate, priorDate)
	w.blank()
	w.groupLabel("Assets")
	w.groupLabel("Non-Current Assets")
	for _, label := range section(models.CMALineNonCurrentAsset) {
		w.line(label, cur(models.CMALineNonCurrentAsset, label), pri(models.CMALineNonCurrentAsset, label))
	}
	w.total("Total Non-Current Assets", view.Figures.TotalNonCurrentAssets, priorTotal(priorView, func(f services.CMAReportFigures) float64 { return f.TotalNonCurrentAssets }))
	w.blank()

	w.groupLabel("Current Assets")
	for _, label := range section(models.CMALineCurrentAsset) {
		w.line(label, cur(models.CMALineCurrentAsset, label), pri(models.CMALineCurrentAsset, label))
	}
	w.total("Total Current Assets", view.Figures.TotalCurrentAssets, priorTotal(priorView, func(f services.CMAReportFigures) float64 { return f.TotalCurrentAssets }))
	w.total("Total Assets", view.Figures.TotalAssets, priorTotal(priorView, func(f services.CMAReportFigures) float64 { return f.TotalAssets }))
	w.blank()

	w.groupLabel("Share Capital")
	shareCapital, priorShareCapital := view.ShareCapital, 0.0
	if priorView != nil {
		priorShareCapital = priorView.ShareCapital
	}
	w.line("Share Capital", &shareCapital, optionalFloat(priorView, priorShareCapital))
	retained, priorRetained := view.Figures.RetainedEarnings, 0.0
	hasPrior := priorView != nil
	if hasPrior {
		priorRetained = priorView.Figures.RetainedEarnings
	}
	w.line("Retained Earnings", &retained, optionalFloat(priorView, priorRetained))
	w.total("Total Shareholders' funds", view.Figures.TotalShareholdersFunds, priorTotal(priorView, func(f services.CMAReportFigures) float64 { return f.TotalShareholdersFunds }))
	w.blank()

	w.groupLabel("Liabilities")
	w.groupLabel("Non-Current liabilities")
	for _, label := range section(models.CMALineNonCurrentLiability) {
		w.line(label, cur(models.CMALineNonCurrentLiability, label), pri(models.CMALineNonCurrentLiability, label))
	}
	w.total("Total non-current liabilities", view.Figures.TotalNonCurrentLiab, priorTotal(priorView, func(f services.CMAReportFigures) float64 { return f.TotalNonCurrentLiab }))
	w.blank()

	w.groupLabel("Current Liabilities")
	for _, label := range section(models.CMALineCurrentLiability) {
		w.line(label, cur(models.CMALineCurrentLiability, label), pri(models.CMALineCurrentLiability, label))
	}
	w.total("Total current liabilities", view.Figures.TotalCurrentLiab, priorTotal(priorView, func(f services.CMAReportFigures) float64 { return f.TotalCurrentLiab }))
	w.total("Total Equity & Liabilities", view.Figures.TotalEquityAndLiab, priorTotal(priorView, func(f services.CMAReportFigures) float64 { return f.TotalEquityAndLiab }))
	w.blank()
	w.blank()

	// C) Other Disclosures
	w.sectionHeader("C) OTHER DISCLOSURES", currentDate, priorDate)
	w.blank()
	w.groupLabel("1.   Capital Strength")
	paidUp, minCap, capExcess := view.Figures.PaidUpCapital, view.Figures.MinCapitalRequired, view.Figures.CapitalExcess
	w.line("a) Paid Up Capital", &paidUp, priorFigure(priorView, func(f services.CMAReportFigures) float64 { return f.PaidUpCapital }))
	w.line("b) Minimum Capital Required", &minCap, priorFigure(priorView, func(f services.CMAReportFigures) float64 { return f.MinCapitalRequired }))
	w.total("c) (a-b) Excess", capExcess, priorTotal(priorView, func(f services.CMAReportFigures) float64 { return f.CapitalExcess }))
	w.blank()

	w.groupLabel("2.  Shareholders' funds")
	totalFunds, minFunds, fundsExcess := view.Figures.TotalShareholdersFunds, view.Figures.MinShareholdersFunds, view.Figures.ShareholdersFundsExcess
	w.line("a) Total Shareholders' funds", &totalFunds, priorFigure(priorView, func(f services.CMAReportFigures) float64 { return f.TotalShareholdersFunds }))
	w.line("b) Minimum shareholders' funds required", &minFunds, priorFigure(priorView, func(f services.CMAReportFigures) float64 { return f.MinShareholdersFunds }))
	w.total("c) (a-b) Excess", fundsExcess, priorTotal(priorView, func(f services.CMAReportFigures) float64 { return f.ShareholdersFundsExcess }))
	w.blank()

	w.groupLabel("3.  Liquidity")
	liquid, minLiquid, liquidExcess := view.Figures.LiquidCapital, view.Figures.MinLiquidCapital, view.Figures.LiquidCapitalExcess
	w.line("a) Liquid Capital", &liquid, priorFigure(priorView, func(f services.CMAReportFigures) float64 { return f.LiquidCapital }))
	w.line("b) Minimum Liquid Capital Required", &minLiquid, priorFigure(priorView, func(f services.CMAReportFigures) float64 { return f.MinLiquidCapital }))
	w.total("c) (a-b) Excess", liquidExcess, priorTotal(priorView, func(f services.CMAReportFigures) float64 { return f.LiquidCapitalExcess }))
	w.blank()
	w.blank()

	w.set(cmaLabelCol, "----------------------------------", styles.label)
	w.set(cmaPriorCol, "----------------------------------", styles.label)
	w.row++
	w.set(cmaLabelCol, view.PreparedByName, styles.label)
	approvedName := view.ApprovedByName
	if approvedName == "" {
		approvedName = "(pending approval)"
	}
	w.set(cmaPriorCol, approvedName, styles.label)
	w.row++
	w.set(cmaLabelCol, view.PreparedByTitle, styles.label)
	w.set(cmaPriorCol, view.ApprovedByTitle, styles.label)
	w.row++

	book.SetColWidth(cmaSheet, "A", "A", 2)
	book.SetColWidth(cmaSheet, "B", "B", 40)
	book.SetColWidth(cmaSheet, "H", "I", 18)
	return book, nil
}

// priorTotal reads one figure off the prior period's view, or 0 if there is
// none — a total always prints both columns, unlike a detail line.
func priorTotal(prior *services.CMAReportView, pick func(services.CMAReportFigures) float64) float64 {
	if prior == nil {
		return 0
	}
	return pick(prior.Figures)
}

// priorFigure is priorTotal as a pointer, for the Other Disclosures rows
// written through line() rather than total().
func priorFigure(prior *services.CMAReportView, pick func(services.CMAReportFigures) float64) *float64 {
	if prior == nil {
		return nil
	}
	v := pick(prior.Figures)
	return &v
}

func optionalFloat(prior *services.CMAReportView, value float64) *float64 {
	if prior == nil {
		return nil
	}
	return &value
}
