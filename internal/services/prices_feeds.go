package services

// Feed adapters: turning what a price source actually sends into PriceInput.
//
// The sources this firm has are files, not APIs. The NSE publishes a daily
// price list, the CBK publishes bond prices and auction results, and the
// custodian sends a valuation statement — all of them delimited text that
// arrives by download or email. So an adapter here is a parser, and the one
// thing it owes the caller is to be strict about the layout: a feed whose
// columns have moved must fail loudly rather than load the volume column as
// a price.
//
// Deliberately no HTTP scrapers. The FX service scrapes CBK because that
// endpoint was found and pinned to a specific table id (see fx.go), and it
// still carries a plausibility check on every figure because the table shape
// can move underneath it. Guessing at an NSE endpoint would give this file
// the fragility without the verification, and a price feed that quietly
// stops is worse than one somebody has to upload — the staleness report makes
// an upload nobody did visible, which is exactly what it is for.
//
// Registering a scraper later means adding to priceFeedLayouts and calling
// IngestPrices with what it returns; nothing else here changes.

import (
	"encoding/csv"
	"fmt"
	"io"
	"strings"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"
)

// Known layouts. Named for the source and the document, because "the NSE
// feed" has meant three different column orders over the years and a loader
// has to say which one it is reading.
const (
	// The NSE daily price list, as downloaded: code, name, then the day's
	// prices. The closing price is what a valuation reads.
	LayoutNSEDaily = "NSE_DAILY"
	// CBK bond prices: the over-the-counter clean price per 100 nominal.
	LayoutCBKBondPrices = "CBK_BOND_PRICES"
	// A custodian or counterparty valuation statement.
	LayoutCustodianValuation = "CUSTODIAN_VALUATION"
	// Our own two-column shape, for a figure somebody has from a source with
	// no layout of its own: code and price, nothing else.
	LayoutSimple = "SIMPLE"
)

// priceFeedLayout describes where in a row each field is, and what the rows
// mean once parsed.
type priceFeedLayout struct {
	name string
	// Column headers that must be present, matched case-insensitively with
	// spaces and underscores ignored. The parser finds them by name rather
	// than by position, so a source adding a column in the middle does not
	// silently shift every value.
	codeHeader  string
	priceHeader string
	dateHeader  string
	// Used when the file carries no date column — a daily list is usually
	// named by its date rather than dated in its rows, so the caller supplies
	// one.
	dateFromCaller bool
	priceType      string
	source         string
	// Divides the quoted figure. CBK quotes a bond price per 100 nominal,
	// which is a percentage of face rather than a price per unit.
	per100Nominal bool
}

var priceFeedLayouts = map[string]priceFeedLayout{
	LayoutNSEDaily: {
		name: LayoutNSEDaily, codeHeader: "code", priceHeader: "closing price",
		dateHeader: "date", dateFromCaller: true,
		priceType: "CLOSE", source: "FEED_NSE",
	},
	LayoutCBKBondPrices: {
		name: LayoutCBKBondPrices, codeHeader: "issue no", priceHeader: "clean price",
		dateHeader: "date", dateFromCaller: true,
		priceType: "CLEAN", source: "FEED_CBK", per100Nominal: true,
	},
	LayoutCustodianValuation: {
		name: LayoutCustodianValuation, codeHeader: "security", priceHeader: "price",
		dateHeader: "valuation date",
		priceType:  "VALUATION", source: "CUSTODIAN",
	},
	LayoutSimple: {
		name: LayoutSimple, codeHeader: "code", priceHeader: "price",
		dateHeader: "date", dateFromCaller: true,
		priceType: "CLOSE", source: "COUNTERPARTY",
	},
}

// FeedLoadInput is one delimited file being loaded.
type FeedLoadInput struct {
	Layout string `json:"layout"`
	// The file's text. Comma or tab delimited, with a header row.
	Content string `json:"content"`
	// The date the file is for, when its rows carry no date of their own.
	PriceDate string `json:"price_date"`
	// Where the file came from, for the audit trail: a filename, a download
	// URL, the email it arrived on.
	Reference string `json:"reference"`
	// Overrides the layout's source. For a layout used by more than one
	// counterparty.
	Source string `json:"source"`
}

// ListPriceFeedLayouts names the layouts a file can be loaded as, so a client
// does not have to hard-code them.
func ListPriceFeedLayouts() []map[string]string {
	layouts := make([]map[string]string, 0, len(priceFeedLayouts))
	for _, name := range []string{
		LayoutNSEDaily, LayoutCBKBondPrices, LayoutCustodianValuation, LayoutSimple,
	} {
		layout := priceFeedLayouts[name]
		layouts = append(layouts, map[string]string{
			"layout": layout.name, "source": layout.source,
			"price_type":  layout.priceType,
			"code_column": layout.codeHeader, "price_column": layout.priceHeader,
			"needs_price_date": fmt.Sprint(layout.dateFromCaller),
		})
	}
	return layouts
}

// LoadPriceFeed parses a file and ingests what it holds.
//
// Parsing is all-or-nothing and ingesting is per row, which is the split that
// matters: a file whose columns have moved is a different file and must not
// be half-loaded, but a row naming an instrument that is not on the master is
// one rejected row in an otherwise good load.
func LoadPriceFeed(actor *models.User, input FeedLoadInput) (*PriceIngestReport, error) {
	inputs, err := ParsePriceFeed(input)
	if err != nil {
		return nil, err
	}
	if len(inputs) == 0 {
		return nil, BadRequest("That file carried no priced rows")
	}
	return IngestPrices(actor, inputs)
}

// ParsePriceFeed turns a file into prices without storing anything, so a
// loader can be shown what a file holds before it is committed.
func ParsePriceFeed(input FeedLoadInput) ([]PriceInput, error) {
	layout, known := priceFeedLayouts[strings.ToUpper(strings.TrimSpace(input.Layout))]
	if !known {
		return nil, BadRequest("Unknown feed layout. " + layoutNames())
	}

	content := strings.TrimSpace(input.Content)
	if content == "" {
		return nil, BadRequest("The file is empty")
	}

	reader := csv.NewReader(strings.NewReader(content))
	reader.Comma = delimiterOf(content)
	// A daily price list routinely has a trailing notes column on some rows
	// and not others, which would otherwise reject the whole file.
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true

	header, err := reader.Read()
	if err != nil {
		return nil, BadRequest("Could not read the file's header row")
	}
	columns := indexHeaders(header)

	codeAt, found := columns[normaliseHeader(layout.codeHeader)]
	if !found {
		return nil, BadRequest(fmt.Sprintf(
			"This file has no %q column, so it is not a %s file",
			layout.codeHeader, layout.name))
	}
	priceAt, found := columns[normaliseHeader(layout.priceHeader)]
	if !found {
		return nil, BadRequest(fmt.Sprintf(
			"This file has no %q column, so it is not a %s file",
			layout.priceHeader, layout.name))
	}
	dateAt, hasDateColumn := columns[normaliseHeader(layout.dateHeader)]

	fileDate := normaliseDate(strings.TrimSpace(input.PriceDate))
	if !hasDateColumn && fileDate == "" {
		return nil, BadRequest(
			"This file carries no date column, so say which date it is for")
	}

	source := strings.ToUpper(strings.TrimSpace(input.Source))
	if source == "" {
		source = layout.source
	}

	var prices []PriceInput
	row := 1
	for {
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, BadRequest(fmt.Sprintf("Could not read row %d of the file", row+1))
		}
		row++

		if codeAt >= len(record) || priceAt >= len(record) {
			continue
		}
		code := strings.TrimSpace(record[codeAt])
		figure := cleanFeedNumber(record[priceAt])
		// A suspended counter has a code and a blank price, and a totals row
		// has a price and no code. Neither is a price.
		if code == "" || figure == "" {
			continue
		}
		if layout.per100Nominal {
			scaled, err := scalePer100(figure)
			if err != nil {
				return nil, BadRequest(fmt.Sprintf(
					"Row %d of the file has %q where a price should be", row, record[priceAt]))
			}
			figure = scaled
		}

		priceDate := fileDate
		if hasDateColumn && dateAt < len(record) {
			if inRow := normaliseDate(strings.TrimSpace(record[dateAt])); inRow != "" {
				priceDate = inRow
			}
		}

		prices = append(prices, PriceInput{
			SecurityCode: code, PriceDate: priceDate,
			PriceType: layout.priceType, Price: figure,
			Source: source,
			SourceReference: strings.TrimSpace(fmt.Sprintf("%s %s",
				layout.name, strings.TrimSpace(input.Reference))),
		})
	}
	return prices, nil
}

/* ---- parsing helpers --------------------------------------------------- */

// delimiterOf picks the delimiter off the header row. A price list arrives as
// either, depending on who exported it.
func delimiterOf(content string) rune {
	header := content
	if end := strings.IndexAny(content, "\r\n"); end > 0 {
		header = content[:end]
	}
	if strings.Count(header, "\t") > strings.Count(header, ",") {
		return '\t'
	}
	return ','
}

// indexHeaders maps each normalised header onto its column. The first
// occurrence wins, since a duplicated header is a malformed export rather
// than two fields.
func indexHeaders(header []string) map[string]int {
	columns := make(map[string]int, len(header))
	for index, name := range header {
		key := normaliseHeader(name)
		if key == "" {
			continue
		}
		if _, seen := columns[key]; !seen {
			columns[key] = index
		}
	}
	return columns
}

// normaliseHeader makes "Closing Price", "closing_price" and "CLOSING PRICE"
// the same column, because they are.
func normaliseHeader(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	name = strings.NewReplacer("_", " ", "-", " ", ".", "", "(", "", ")", "").Replace(name)
	return strings.Join(strings.Fields(name), " ")
}

// cleanFeedNumber strips what an exported price list puts around a figure:
// thousands separators, a currency label, and the dash a suspended counter
// carries instead of a price.
func cleanFeedNumber(raw string) string {
	cleaned := strings.TrimSpace(raw)
	cleaned = strings.NewReplacer(",", "", " ", "", "KES", "", "Kshs", "").Replace(cleaned)
	if cleaned == "-" || cleaned == "" || strings.EqualFold(cleaned, "n/a") {
		return ""
	}
	return cleaned
}

func scalePer100(figure string) (string, error) {
	quoted, err := money.NumericFromString(figure)
	if err != nil {
		return "", err
	}
	hundred, err := money.NumericFromString("100")
	if err != nil {
		return "", err
	}
	// Divided once, here, rather than carried as a percentage and divided at
	// every use. A price per unit is what every reader of the master expects.
	per, err := quoted.Div(hundred)
	if err != nil {
		return "", err
	}
	return per.String(), nil
}

func layoutNames() string {
	names := make([]string, 0, len(priceFeedLayouts))
	for name := range priceFeedLayouts {
		names = append(names, name)
	}
	return "Known layouts: " + strings.Join(names, ", ")
}
