// Package pdf builds the client-facing portfolio statement as a real PDF
// document — drawn from data, not captured from the DOM. That's the whole
// point of moving it server-side: a row is either fully on the current page
// or fully on the next one, so a section can never be sliced in half the way
// the html2canvas capture was, and there's no CSS for a renderer to
// misinterpret, so the allocation bars can't come out blank either.
package pdf

import (
	"bytes"
	"fmt"
	"time"

	"fundmanagementbackend/internal/branding"

	"github.com/johnfercher/maroto/v2"
	"github.com/johnfercher/maroto/v2/pkg/components/col"
	"github.com/johnfercher/maroto/v2/pkg/components/image"
	"github.com/johnfercher/maroto/v2/pkg/components/line"
	"github.com/johnfercher/maroto/v2/pkg/components/row"
	"github.com/johnfercher/maroto/v2/pkg/components/text"
	"github.com/johnfercher/maroto/v2/pkg/config"
	"github.com/johnfercher/maroto/v2/pkg/consts/align"
	"github.com/johnfercher/maroto/v2/pkg/consts/extension"
	"github.com/johnfercher/maroto/v2/pkg/consts/fontstyle"
	"github.com/johnfercher/maroto/v2/pkg/consts/orientation"
	"github.com/johnfercher/maroto/v2/pkg/consts/pagesize"
	"github.com/johnfercher/maroto/v2/pkg/core"
	"github.com/johnfercher/maroto/v2/pkg/props"
)

// PortfolioRow is one line of the portfolio table. Field names deliberately
// mirror PortfolioSummary on the frontend so mapping from the existing
// handler is a straight copy.
type PortfolioRow struct {
	Name       string
	ClientName string
	Mandate    string
	Status     string
	Placed     float64
	AUM        float64
	Custodian  string
}

// AllocationSlice is one bar in the "asset allocation" section — one entry
// per asset class, e.g. {"Sukuk", 20}, {"Wakala fixed deposits", 45}.
type AllocationSlice struct {
	Label   string
	Percent float64
}

// StatementData is everything the document needs. Gather this in the
// handler from your existing services — nothing in this package touches the
// database.
type StatementData struct {
	ClientName  string
	GeneratedAt time.Time
	Portfolios  []PortfolioRow
	Allocation  []AllocationSlice
}

var (
	ink      = props.Color{Red: 31, Green: 59, Blue: 54}   // #1F3B36 — matches the app's nav colour
	gold     = props.Color{Red: 184, Green: 134, Blue: 47} // #B8862F — matches the app's accent
	grey     = props.Color{Red: 120, Green: 120, Blue: 120}
	trackBg  = props.Color{Red: 228, Green: 225, Blue: 216} // #E4E1D8 — bar track
	headerBg = props.Color{Red: 244, Green: 243, Blue: 239}
)

// BuildPortfolioStatementPDF renders the statement and returns the finished
// PDF bytes, ready to write straight into an HTTP response.
func BuildPortfolioStatementPDF(data StatementData) ([]byte, error) {
	cfg := config.NewBuilder().
		WithOrientation(orientation.Vertical).
		WithPageSize(pagesize.A4).
		WithLeftMargin(15).
		WithTopMargin(15).
		WithRightMargin(15).
		WithBottomMargin(18).
		Build()

	m := maroto.New(cfg)

	if err := m.RegisterFooter(footerRows()...); err != nil {
		return nil, fmt.Errorf("register portfolio statement footer: %w", err)
	}

	addHeader(m, data)
	addPortfolioTable(m, data.Portfolios)
	addAllocationSection(m, data.Allocation)

	document, err := m.Generate()
	if err != nil {
		return nil, fmt.Errorf("generate portfolio statement pdf: %w", err)
	}
	return document.GetBytes(), nil
}

// addHeader puts the firm's mark at the top of the statement and nothing
// else of the firm's: where it is registered and how to reach it belong in
// the footer, which footerRows draws on every page.
func addHeader(m core.Maroto, data StatementData) {
	m.AddRow(14,
		image.NewFromBytesCol(4, branding.Logo, extension.Png, props.Rect{
			Left:    0,
			Top:     1,
			Percent: 100,
		}),
		text.NewCol(8, data.GeneratedAt.Format("2 Jan 2006"), props.Text{
			Align: align.Right,
			Top:   4,
			Size:  9,
			Color: &grey,
		}),
	)
	m.AddRow(8,
		text.NewCol(12, "Portfolio Statement", props.Text{
			Style: fontstyle.Bold,
			Size:  18,
		}),
	)
	m.AddRow(6,
		text.NewCol(12, data.ClientName, props.Text{
			Size:  11,
			Color: &grey,
		}),
	)
	m.AddRow(4, line.NewCol(12))
}

// footerRows are the firm's particulars, set at the foot of every page the
// way a letterhead's own footer carries them.
func footerRows() []core.Row {
	return []core.Row{
		footerLine(4, branding.AddressLine(), fontstyle.Bold, ink),
		footerLine(4, branding.ContactLine(), fontstyle.Normal, grey),
	}
}

// footerLine is one centred line of the footer.
func footerLine(height float64, content string, style fontstyle.Type, colour props.Color) core.Row {
	return row.New(height).Add(
		text.NewCol(12, content, props.Text{
			Align: align.Center,
			Size:  7,
			Style: style,
			Color: &colour,
		}),
	)
}

func addPortfolioTable(m core.Maroto, rows []PortfolioRow) {
	m.AddRow(8,
		text.NewCol(12, "Portfolios", props.Text{Style: fontstyle.Bold, Size: 12, Top: 2}),
	)

	// Header row for the table. WithStyle tints the whole row so it reads as
	// a table head even though maroto has no dedicated "thead" component.
	headerCols := []core.Col{
		text.NewCol(3, "Portfolio", props.Text{Style: fontstyle.Bold, Size: 8}),
		text.NewCol(3, "Mandate", props.Text{Style: fontstyle.Bold, Size: 8}),
		text.NewCol(2, "Status", props.Text{Style: fontstyle.Bold, Size: 8}),
		text.NewCol(2, "Placed", props.Text{Style: fontstyle.Bold, Size: 8, Align: align.Right}),
		text.NewCol(2, "AUM", props.Text{Style: fontstyle.Bold, Size: 8, Align: align.Right}),
	}
	for _, c := range headerCols {
		c.WithStyle(&props.Cell{BackgroundColor: &headerBg})
	}
	m.AddRow(7, headerCols...)

	for _, row := range rows {
		m.AddRow(7,
			text.NewCol(3, row.Name, props.Text{Size: 8}),
			text.NewCol(3, row.Mandate, props.Text{Size: 8}),
			text.NewCol(2, row.Status, props.Text{Size: 8}),
			text.NewCol(2, formatKsh(row.Placed), props.Text{Size: 8, Align: align.Right}),
			text.NewCol(2, formatKsh(row.AUM), props.Text{Size: 8, Align: align.Right}),
		)
		m.AddRow(2, line.NewCol(12)) // hairline separator, not a page-filling border
	}
}

// addAllocationSection draws one full-width row per asset class: a label, a
// percentage, and a bar built from two adjacent coloured cells. Column
// widths only come in whole twelfths, so the bar's resolution is ~8.3% per
// unit — fine for a statement meant to be read, not measured with a ruler.
//
// For pixel-exact bars instead of twelfths, render each bar as a tiny raster
// image (Go's image/draw, filled to the exact percentage) and place it with
// maroto's image column instead of two coloured cells. Check
// `go doc github.com/johnfercher/maroto/v2/pkg/components/image` for the
// exact "from bytes" constructor name in the version you install — it's a
// close sibling of NewFromFileCol but I don't want to assert its exact
// signature without you confirming it against your installed version.
func addAllocationSection(m core.Maroto, slices []AllocationSlice) {
	m.AddRow(10,
		text.NewCol(12, "Asset allocation", props.Text{Style: fontstyle.Bold, Size: 12, Top: 4}),
	)

	const barUnits = 8 // out of 12 — leaves 4 units for the label+percent gutter alignment

	for _, slice := range slices {
		filled := int(slice.Percent/100*float64(barUnits) + 0.5) // round to nearest unit
		if filled > barUnits {
			filled = barUnits
		}
		empty := barUnits - filled

		row := []core.Col{
			text.NewCol(3, slice.Label, props.Text{Size: 9}),
			text.NewCol(1, fmt.Sprintf("%.1f%%", slice.Percent), props.Text{Size: 9, Align: align.Right}),
		}
		if filled > 0 {
			filledCol := col.New(filled)
			filledCol.WithStyle(&props.Cell{BackgroundColor: &gold})
			row = append(row, filledCol)
		}
		if empty > 0 {
			emptyCol := col.New(empty)
			emptyCol.WithStyle(&props.Cell{BackgroundColor: &trackBg})
			row = append(row, emptyCol)
		}
		m.AddRow(8, row...)
	}
}

func formatKsh(amount float64) string {
	return fmt.Sprintf("KSh %s", commaSeparate(amount))
}

// commaSeparate is a minimal thousands-separator formatter so this file has
// no extra dependency. Swap in your existing lib/format equivalent if the Go
// side already has one — this is deliberately the simplest thing that works.
func commaSeparate(amount float64) string {
	whole := int64(amount)
	s := fmt.Sprintf("%d", whole)
	var out bytes.Buffer
	for i, digit := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			out.WriteByte(',')
		}
		out.WriteRune(digit)
	}
	return out.String()
}
