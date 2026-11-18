package handlers

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"

	"fundmanagementbackend/internal/branding"
	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
	"github.com/go-pdf/fpdf"
)

// The holdings report as a PDF, in the shape the custodian statement prints:
// the firm's letterhead, the valuation date, then region by region and class
// by class with a subtotal closing each block, and the fund's totals at the
// end. Landscape, because the statement is fifteen columns wide.
//
// The figures are the same ones the workbook writes, from the same report, so
// the two cannot disagree.

// pdfColumn is one printed column: its heading, its width in mm, and how the
// figure in it is aligned.
type pdfColumn struct {
	header string
	width  float64
	align  string
}

// pdfColumns is the statement's own column order. The headings are short
// because the column is as wide as its figures, not as its name. The profit
// columns are named for what a Shariah-compliant holding earns; nothing here
// is interest.
var pdfColumns = []pdfColumn{
	{"Security Code", 19, "L"},
	{"Security Name", 47, "L"},
	{"Maturity", 16, "L"},
	{"Profit %", 12, "R"},
	{"Holding", 24, "R"},
	{"Mkt Price", 16, "R"},
	{"Market Value", 24, "R"},
	{"Book Value", 24, "R"},
	{"Accrued", 20, "R"},
	{"Avg Cost", 14, "R"},
	{"Ccy", 10, "C"},
	{"Exch Rate", 13, "R"},
	{"% Mkt Val", 13, "R"},
	{"% Class", 13, "R"},
	{"Type", 12, "C"},
}

// Column positions the totals and subtotals line up against.
const (
	pdfColMarket  = 6
	pdfColBook    = 7
	pdfColAccrued = 8
	pdfColShare   = 12
	pdfColByClass = 13
)

// The firm's colours, as the letterhead uses them.
var (
	pdfNavy  = [3]int{27, 42, 91}
	pdfBlue  = [3]int{46, 104, 169}
	pdfPeach = [3]int{244, 166, 118}
	pdfInk   = [3]int{23, 38, 59}
	pdfMuted = [3]int{113, 128, 145}
	pdfBand  = [3]int{238, 242, 246}
	pdfRule  = [3]int{155, 176, 171}
	pdfHair  = [3]int{237, 241, 243}
)

const (
	pdfRowHeight = 4.4
	pdfFontSize  = 6.0
	// What the totals block needs at the foot of a page, so it is never split:
	// the fund's own subtotal row, a gap, and the two boxed lines under it.
	pdfTotalsHeight = 5 + 2 + 5.5 + 5.5 + 2
	// What the footer occupies: the rule, the registered address, the
	// contacts, and the run-and-page line under them. Content stops here.
	pdfFooterHeight = 22
)

// FundHoldingsPDFHandler GET /api/funds/{fundID}/holdings.pdf
func FundHoldingsPDFHandler(w http.ResponseWriter, r *http.Request) {
	report, err := services.FundHoldings(chi.URLParam(r, "fundID"), r.URL.Query().Get("valuation_date"))
	if err != nil {
		writeError(w, err)
		return
	}

	document, err := BuildHoldingsPDF(report)
	if err != nil {
		writeError(w, err)
		return
	}

	name := fmt.Sprintf("holdings-%s-%s.pdf", strings.ToLower(report.FundCode), report.ValuationDate)
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(document)
}

// holdingsPDF is one document being written.
type holdingsPDF struct {
	pdf    *fpdf.Fpdf
	report *services.FundHoldingsReport
	// tr renders a Go string in the font's own encoding. A security name is
	// keyed by an operator and may carry anything; without this the name
	// would print as mojibake rather than as what was typed.
	tr func(string) string
}

// BuildHoldingsPDF renders the report. Separate from the handler so the
// document can be built and looked at without a request.
func BuildHoldingsPDF(report *services.FundHoldingsReport) ([]byte, error) {
	pdf := fpdf.New("L", "mm", "A4", "")
	pdf.SetMargins(10, 8, 10)
	pdf.SetAutoPageBreak(true, pdfFooterHeight)
	pdf.SetTitle(fmt.Sprintf("Portfolio Holdings Report - %s", report.FundCode), true)
	pdf.SetAuthor("Salaam Investment Bank (K) Ltd", true)
	pdf.AliasNbPages("{nb}")

	pdf.RegisterImageOptionsReader("logo", fpdf.ImageOptions{ImageType: "PNG"},
		bytes.NewReader(branding.Logo))

	out := &holdingsPDF{pdf: pdf, report: report, tr: pdf.UnicodeTranslatorFromDescriptor("")}

	// Every page carries the letterhead and the column headings, so a page on
	// its own still says whose report it is and what the columns are.
	pdf.SetHeaderFunc(out.pageHead)
	pdf.SetFooterFunc(out.pageFoot)

	pdf.AddPage()
	out.body()
	out.totals()

	var buffer bytes.Buffer
	if err := pdf.Output(&buffer); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func (h *holdingsPDF) fill(colour [3]int) { h.pdf.SetFillColor(colour[0], colour[1], colour[2]) }
func (h *holdingsPDF) text(colour [3]int) { h.pdf.SetTextColor(colour[0], colour[1], colour[2]) }
func (h *holdingsPDF) draw(colour [3]int) { h.pdf.SetDrawColor(colour[0], colour[1], colour[2]) }

func (h *holdingsPDF) usable() (left, width float64) {
	left, _, right, _ := h.pdf.GetMargins()
	page, _ := h.pdf.GetPageSize()
	return left, page - left - right
}

// pageHead draws the letterhead, the report's title block and the column
// headings at the top of a page.
func (h *holdingsPDF) pageHead() {
	pdf := h.pdf
	left, usable := h.usable()

	// The mark alone heads the page — the registered address and contacts
	// sit in the footer, not up here beside it. Sized by height, which is
	// what the top of the page can spare.
	const markHeight = 13.0
	markWidth := branding.LogoWidthFor(markHeight)
	pdf.ImageOptions("logo", left, 6, markWidth, markHeight,
		false, fpdf.ImageOptions{ImageType: "PNG"}, 0, "")

	pdf.SetXY(left+markWidth, 6)
	pdf.SetFont("Helvetica", "B", 13)
	h.text(pdfNavy)
	pdf.CellFormat(usable-markWidth, 6, "INTERNAL PORTFOLIO HOLDINGS REPORT", "", 2, "R", false, 0, "")
	pdf.SetFont("Helvetica", "", 9)
	h.text(pdfBlue)
	pdf.CellFormat(usable-markWidth, 5, "Valuation Date - "+h.report.ValuationDate, "", 2, "R", false, 0, "")
	if !strings.EqualFold(h.report.Status, "FINAL") {
		pdf.SetFont("Helvetica", "B", 8)
		h.text(pdfPeach)
		pdf.CellFormat(usable-markWidth, 4.5, "DRAFT - not yet finalised", "", 2, "R", false, 0, "")
	}

	top := 6 + markHeight
	if y := pdf.GetY(); y > top {
		top = y
	}
	top += 2.5

	// The peach rule the letterhead carries, continued across the page.
	h.draw(pdfPeach)
	pdf.SetLineWidth(0.6)
	pdf.Line(left, top, left+usable, top)
	pdf.SetLineWidth(0.2)

	// Whose portfolio, and what the figures are counted in.
	pdf.SetXY(left, top+1.5)
	h.fill(pdfBand)
	h.text(pdfInk)
	pdf.SetFont("Helvetica", "B", 8)
	pdf.CellFormat(usable*0.62, 5,
		h.tr(fmt.Sprintf("  Portfolio Name: %s (%s)", h.report.FundName, h.report.FundCode)),
		"", 0, "L", true, 0, "")
	pdf.SetFont("Helvetica", "", 8)
	pdf.CellFormat(usable*0.38, 5, fmt.Sprintf("Currency: %s  ", currencyName(h.report.Currency)),
		"", 1, "R", true, 0, "")

	pdf.Ln(1.5)
	h.columnHeads()
}

// currencyName spells the reporting currency out, as the statement does.
func currencyName(code string) string {
	switch strings.ToUpper(code) {
	case "KES":
		return "Kenyan Shillings"
	case "USD":
		return "US Dollars"
	case "GBP":
		return "Pounds Sterling"
	case "EUR":
		return "Euro"
	}
	return code
}

func (h *holdingsPDF) columnHeads() {
	pdf := h.pdf
	left, _ := h.usable()
	pdf.SetX(left)
	pdf.SetFont("Helvetica", "B", 6)
	h.fill(pdfNavy)
	pdf.SetTextColor(255, 255, 255)
	for _, column := range pdfColumns {
		pdf.CellFormat(column.width, 6, column.header, "", 0, column.align, true, 0, "")
	}
	pdf.Ln(6)
	h.text(pdfInk)
}

// pageFoot carries the firm's particulars: where it is registered and how to
// reach it. These used to ride along with the mark at the top of the page;
// the head now carries the mark alone and they sit down here, on every page,
// the way a letterhead's own footer does.
func (h *holdingsPDF) pageFoot() {
	pdf := h.pdf
	left, usable := h.usable()

	pdf.SetY(-pdfFooterHeight + 3)
	h.draw(pdfPeach)
	pdf.SetLineWidth(0.5)
	pdf.Line(left, pdf.GetY(), left+usable, pdf.GetY())
	pdf.SetLineWidth(0.2)

	pdf.SetY(-pdfFooterHeight + 4.5)
	pdf.SetX(left)
	pdf.SetFont("Helvetica", "B", 6.5)
	h.text(pdfNavy)
	pdf.CellFormat(usable, 4, h.tr(branding.AddressLine()), "", 1, "C", false, 0, "")

	pdf.SetX(left)
	pdf.SetFont("Helvetica", "", 6.5)
	h.text(pdfMuted)
	pdf.CellFormat(usable, 4, h.tr(branding.ContactLine()), "", 1, "C", false, 0, "")

	pdf.SetX(left)
	pdf.CellFormat(usable/2, 4.5, "Report run "+h.report.GeneratedAt, "", 0, "L", false, 0, "")
	pdf.CellFormat(usable/2, 4.5, fmt.Sprintf("Page %d of {nb}", pdf.PageNo()), "", 0, "R", false, 0, "")
}

// body prints each region, its classes and their holdings, closing every
// block with its subtotal.
func (h *holdingsPDF) body() {
	for _, region := range h.report.Regions {
		for _, class := range region.Classes {
			h.groupRow(fmt.Sprintf("%s - %s", titleWord(region.Region), class.AssetClassName))
			for _, holding := range class.Holdings {
				h.holdingRow(holding)
			}
			h.subtotal("Total for class - "+class.AssetClassName,
				class.MarketValue, class.BookValue, class.AccruedProfit, class.PctOfTotal, 100, false)
		}
		h.subtotal("Total for "+titleWord(region.Region),
			region.MarketValue, region.BookValue, region.AccruedProfit, region.PctOfTotal, 0, true)
	}
}

func (h *holdingsPDF) groupRow(label string) {
	pdf := h.pdf
	left, usable := h.usable()

	pdf.SetX(left)
	pdf.SetFont("Helvetica", "B", 6.5)
	h.fill(pdfBand)
	h.text(pdfNavy)
	pdf.CellFormat(usable, 5, h.tr("  "+label), "", 1, "L", true, 0, "")
	h.text(pdfInk)
}

func (h *holdingsPDF) holdingRow(holding services.HoldingRow) {
	pdf := h.pdf
	left, _ := h.usable()
	pdf.SetFont("Helvetica", "", pdfFontSize)

	// A security name is the one column that runs long, so the row is as tall
	// as the name needs and every other figure sits on its first line.
	name := h.tr(holding.SecurityName)
	lines := pdf.SplitLines([]byte(name), pdfColumns[1].width-2)
	if len(lines) == 0 {
		lines = [][]byte{{}}
	}
	height := float64(len(lines)) * pdfRowHeight

	// Start a fresh page rather than split a holding across two.
	_, pageHeight := pdf.GetPageSize()
	if pdf.GetY()+height > pageHeight-pdfFooterHeight {
		pdf.AddPage()
	}

	maturity := ""
	if holding.MaturityDate != nil {
		maturity = *holding.MaturityDate
	}

	values := []string{
		h.tr(holding.SecurityCode),
		"", // the name is drawn on its own, wrapped
		maturity,
		blankZero(holding.ProfitRatePct, "%.2f"),
		blankZero(holding.Holding, "%s"),
		blankZero(holding.MarketPrice, "%.4f"),
		money(holding.MarketValueBase),
		money(holding.BookValue * holding.ExchangeRate),
		blankZero(holding.AccruedProfit*holding.ExchangeRate, "%s"),
		blankZero(holding.AverageCost, "%.2f"),
		h.tr(holding.Currency),
		fmt.Sprintf("%.4f", holding.ExchangeRate),
		fmt.Sprintf("%.2f%%", holding.PctOfMarketValue),
		fmt.Sprintf("%.2f%%", holding.PctByClass),
		h.tr(holding.InstrumentType),
	}

	y := pdf.GetY()
	x := left
	for i, column := range pdfColumns {
		pdf.SetXY(x, y)
		if i == 1 {
			pdf.MultiCell(column.width, pdfRowHeight, name, "", "L", false)
		} else {
			pdf.CellFormat(column.width, height, values[i], "", 0, column.align, false, 0, "")
		}
		x += column.width
	}

	pdf.SetXY(left, y+height)
	h.draw(pdfHair)
	pdf.Line(left, pdf.GetY(), x, pdf.GetY())
}

// widthOf is the width of the columns from first up to but not including last.
func widthOf(first, last int) float64 {
	total := 0.0
	for i := first; i < last; i++ {
		total += pdfColumns[i].width
	}
	return total
}

// subtotal closes a block. byClass is the share within the class, which is
// 100% on a class subtotal and meaningless on a region one.
func (h *holdingsPDF) subtotal(label string, market, bookValue, accrued,
	pctOfTotal, byClass float64, heavy bool) {

	pdf := h.pdf
	left, _ := h.usable()
	pdf.SetX(left)
	pdf.SetFont("Helvetica", "B", 6.5)
	if heavy {
		h.fill(pdfBand)
	}
	h.text(pdfInk)

	labelWidth := widthOf(0, pdfColMarket)
	h.draw(pdfRule)
	y := pdf.GetY()
	pdf.Line(left+labelWidth, y, left+labelWidth+widthOf(pdfColMarket, pdfColAccrued+1), y)

	pdf.CellFormat(labelWidth, 5, h.tr("  "+label), "", 0, "L", heavy, 0, "")
	pdf.CellFormat(pdfColumns[pdfColMarket].width, 5, money(market), "", 0, "R", heavy, 0, "")
	pdf.CellFormat(pdfColumns[pdfColBook].width, 5, money(bookValue), "", 0, "R", heavy, 0, "")
	pdf.CellFormat(pdfColumns[pdfColAccrued].width, 5, blankZero(accrued, "%s"), "", 0, "R", heavy, 0, "")
	pdf.CellFormat(widthOf(pdfColAccrued+1, pdfColShare), 5, "", "", 0, "R", heavy, 0, "")
	pdf.CellFormat(pdfColumns[pdfColShare].width, 5, fmt.Sprintf("%.2f%%", pctOfTotal), "", 0, "R", heavy, 0, "")
	byClassText := ""
	if byClass > 0 {
		byClassText = fmt.Sprintf("%.2f%%", byClass)
	}
	pdf.CellFormat(pdfColumns[pdfColByClass].width, 5, byClassText, "", 0, "R", heavy, 0, "")
	pdf.CellFormat(pdfColumns[len(pdfColumns)-1].width, 5, "", "", 1, "R", heavy, 0, "")
}

// totals closes the report the way the statement closes it: the fund's own
// total across the money columns, then what is unsettled and the two together,
// boxed under them.
func (h *holdingsPDF) totals() {
	pdf := h.pdf
	left, _ := h.usable()

	// The block is never split: a total on a page of its own says nothing.
	_, pageHeight := pdf.GetPageSize()
	if pdf.GetY()+pdfTotalsHeight > pageHeight-pdfFooterHeight {
		pdf.AddPage()
	}

	h.subtotal("Total for "+h.report.FundName, h.report.TotalMarketValue,
		h.report.TotalBookValue, h.report.TotalAccruedProfit, 100, 0, true)

	labelWidth := widthOf(0, pdfColMarket)
	figure := pdfColumns[pdfColMarket].width
	line := func(label string, value float64, strong bool) {
		pdf.SetX(left + labelWidth - 62)
		if strong {
			pdf.SetFont("Helvetica", "B", 8)
			h.fill(pdfNavy)
			pdf.SetTextColor(255, 255, 255)
		} else {
			pdf.SetFont("Helvetica", "B", 7)
			h.fill(pdfBand)
			h.text(pdfInk)
		}
		h.draw(pdfRule)
		pdf.CellFormat(62, 5.5, h.tr(label+"  "), "1", 0, "R", true, 0, "")
		pdf.CellFormat(figure+8, 5.5, money(value)+"  ", "1", 1, "R", true, 0, "")
		h.text(pdfInk)
	}

	pdf.Ln(2)
	line("Unsettled Creations & Liquidations", h.report.UnsettledCreationsLiquidations, false)
	line("TOTAL ASSETS", h.report.TotalAssets, true)

	if len(h.report.Warnings) > 0 {
		pdf.Ln(3)
		pdf.SetX(left)
		pdf.SetFont("Helvetica", "", 7)
		h.text(pdfPeach)
		pdf.MultiCell(0, 4, h.tr("Outside its band: "+strings.Join(h.report.Warnings, " | ")), "", "L", false)
		h.text(pdfInk)
	}
}

// money is the statement's own figure format: thousands separated, two places.
func money(value float64) string {
	return group(fmt.Sprintf("%.2f", value))
}

// blankZero leaves a column empty where the statement leaves it empty — an
// unpriced cash account has no price, and a unit trust accrues no profit —
// rather than printing a nought that reads as a figure.
func blankZero(value float64, format string) string {
	if value == 0 {
		return ""
	}
	if format == "%s" {
		return money(value)
	}
	return group(fmt.Sprintf(format, value))
}

// group puts thousands separators into an already formatted number.
func group(value string) string {
	negative := strings.HasPrefix(value, "-")
	value = strings.TrimPrefix(value, "-")

	whole, fraction := value, ""
	if dot := strings.IndexByte(value, '.'); dot >= 0 {
		whole, fraction = value[:dot], value[dot:]
	}

	var out strings.Builder
	for i, digit := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			out.WriteByte(',')
		}
		out.WriteRune(digit)
	}
	if negative {
		return "-" + out.String() + fraction
	}
	return out.String() + fraction
}
