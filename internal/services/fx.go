// Foreign exchange against the Kenya shilling, sourced from the Central Bank
// of Kenya.
//
// CBK publishes an indicative mean rate per currency each business day and
// offers no API. The figures behind https://www.centralbank.go.ke/forex/ are
// rendered by a wpDataTables plugin whose server-side endpoint returns JSON,
// so this reads that rather than parsing the page: it is the same data the
// page itself draws, in a structured form, and it can be filtered and sorted
// server-side so one small request gets every currency's latest rate.
//
// Everything here treats the source as untrusted. A scraped figure that is
// silently wrong is worse than one that is visibly missing, so a row is only
// accepted when its currency label, date and magnitude all check out, and the
// caller is always told which date's rate it is looking at.
package services

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm/clause"
)

const (
	FXSourceName = "Central Bank of Kenya"
	// The page a user can open to check any figure this service reports.
	FXSourceURL = "https://www.centralbank.go.ke/forex/"

	// The wpDataTables server-side endpoint behind the "Daily KES Exchange
	// Rates" table on that page. Table 193 is the live one: tables 32 and 91,
	// which the older /rates/forex-exchange-rates/ page uses, stopped being
	// updated in January 2024.
	cbkEndpoint = "https://www.centralbank.go.ke/wp-admin/admin-ajax.php?action=get_wdtable&table_id=193"

	// CBK renders dates day-first.
	cbkDateLayout = "02/01/2006"

	// 21 currencies are published per business day; four days of rows is enough
	// to survive a long weekend and still find every currency in one request.
	cbkRowsFetched = 84

	// At most one attempt an hour while today's rate is still unpublished. Once
	// a rate dated today is stored, no further request is made that day.
	fxRefreshInterval = time.Hour

	// A published rate older than this has outlived any weekend or public
	// holiday, and is reported as stale.
	fxStaleAfterDays = 4

	fxRequestTimeout = 12 * time.Second
)

// cbkColumns are the table's columns in order, named exactly as its
// configuration declares them. The endpoint expects DataTables-style
// parameters and returns rows as arrays in this order.
var cbkColumns = []string{
	"date_r",
	"currency",
	"ROUND(jx_views_fx_new_rates.mean,4)",
}

// trackedCurrency ties an ISO code to the label CBK publishes it under, plus
// the band a genuine rate falls inside.
//
// The band is a guard against the table's shape changing under us. If a column
// shifts, the value read as a rate becomes a year, an index or another
// currency's figure, and every one of those falls outside these bounds. The
// bounds are deliberately wide: they exist to catch a parse landing on the
// wrong field, not to second-guess the market.
type trackedCurrency struct {
	Code     string
	CBKLabel string
	Min, Max float64
}

var trackedCurrencies = []trackedCurrency{
	{Code: "USD", CBKLabel: "US DOLLAR", Min: 40, Max: 500},
	{Code: "GBP", CBKLabel: "STG POUND", Min: 60, Max: 700},
	{Code: "EUR", CBKLabel: "EURO", Min: 50, Max: 600},
}

var fxClient = &http.Client{Timeout: fxRequestTimeout}

// fxRefresh serialises refreshes. It is deliberately never waited on by a
// request: a dashboard renders from what is stored, and a refresh happens
// behind it.
var (
	fxRefresh      sync.Mutex
	fxLastAttempt  time.Time
	fxAttemptGuard sync.Mutex
)

/* ---- Read model ---- */

type ExchangeRateView struct {
	Currency string `json:"currency"`
	Label    string `json:"label"`
	// Shillings per one unit of this currency.
	KESPerUnit float64 `json:"kes_per_unit"`
	RateDate   string  `json:"rate_date"`
	AgeDays    int     `json:"age_days"`
	Stale      bool    `json:"stale"`
}

type ExchangeRateSet struct {
	Base      string `json:"base"`
	Source    string `json:"source"`
	SourceURL string `json:"source_url"`
	// The newest date any tracked currency carries. Callers should show it:
	// on a Monday morning this is Friday's rate, which is correct rather than
	// broken, but only if the screen says so.
	RateDate  string             `json:"rate_date"`
	FetchedAt *time.Time         `json:"fetched_at"`
	Stale     bool               `json:"stale"`
	Rates     []ExchangeRateView `json:"rates"`
}

// GetExchangeRates returns the latest stored rate for every tracked currency
// and kicks off a refresh when one is due.
//
// It does not wait for that refresh. The only time a caller blocks on CBK is
// the very first call on a new deployment, when there is nothing stored to
// answer with.
func GetExchangeRates() (*ExchangeRateSet, error) {
	stored, err := latestStoredRates()
	if err != nil {
		return nil, err
	}

	if len(stored) == 0 {
		// Nothing to serve, so this one call waits.
		if err := refreshExchangeRates(context.Background()); err != nil {
			slog.Error("Could not load exchange rates from CBK", "error", err)
		}
		stored, err = latestStoredRates()
		if err != nil {
			return nil, err
		}
	} else if refreshDue(stored) {
		go func() {
			if err := refreshExchangeRates(context.Background()); err != nil {
				slog.Warn("Exchange rate refresh failed; serving the stored rate", "error", err)
			}
		}()
	}

	return buildRateSet(stored), nil
}

// LatestRate returns the most recently published rate for one currency, or nil
// when none is held. The base currency needs no lookup — its own rate is
// always 1, implicitly, with no row ever stored for it.
func LatestRate(code string) (*models.ExchangeRate, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" || code == baseCurrency {
		return nil, nil
	}

	var rate models.ExchangeRate
	err := DB.Where("currency = ?", code).Order("rate_date DESC").First(&rate).Error
	if err != nil {
		return nil, nil
	}
	rate.RateDate = normaliseDate(rate.RateDate)
	return &rate, nil
}

func buildRateSet(stored []models.ExchangeRate) *ExchangeRateSet {
	set := &ExchangeRateSet{
		Base:      baseCurrency,
		Source:    FXSourceName,
		SourceURL: FXSourceURL,
		Rates:     []ExchangeRateView{},
	}

	labels := make(map[string]string, len(trackedCurrencies))
	for _, tracked := range trackedCurrencies {
		labels[tracked.Code] = tracked.CBKLabel
	}

	for _, rate := range stored {
		age := ageInDays(rate.RateDate)
		set.Rates = append(set.Rates, ExchangeRateView{
			Currency:   rate.Currency,
			Label:      labels[rate.Currency],
			KESPerUnit: rate.KESPerUnit,
			RateDate:   rate.RateDate,
			AgeDays:    age,
			Stale:      age > fxStaleAfterDays,
		})

		if rate.RateDate > set.RateDate {
			set.RateDate = rate.RateDate
			fetched := rate.FetchedAt
			set.FetchedAt = &fetched
		}
	}

	if set.RateDate != "" {
		set.Stale = ageInDays(set.RateDate) > fxStaleAfterDays
	}

	// The shilling itself, which CBK has no reason to publish a rate for —
	// one shilling is always worth one shilling. Added so it can be offered
	// and converted into like any other tracked currency, rather than being
	// the one currency the converter can never reach now that it is not the
	// base. Never stale: it is an identity, not something that goes out of
	// date.
	set.Rates = append(set.Rates, ExchangeRateView{
		Currency:   "KES",
		Label:      "KENYA SHILLING",
		KESPerUnit: 1,
		RateDate:   set.RateDate,
	})

	return set
}

// latestStoredRates reads the newest row per tracked currency.
func latestStoredRates() ([]models.ExchangeRate, error) {
	rates := make([]models.ExchangeRate, 0, len(trackedCurrencies))

	for _, tracked := range trackedCurrencies {
		var rate models.ExchangeRate
		err := DB.Where("currency = ?", tracked.Code).
			Order("rate_date DESC").First(&rate).Error
		if err != nil {
			continue // nothing stored for this currency yet
		}
		rate.RateDate = normaliseDate(rate.RateDate)
		rates = append(rates, rate)
	}
	return rates, nil
}

// refreshDue reports whether it is worth asking CBK again. Once a rate dated
// today is held there is nothing further to publish, so the answer is no.
func refreshDue(stored []models.ExchangeRate) bool {
	today := time.Now().Format(dateLayout)
	for _, rate := range stored {
		if rate.RateDate >= today {
			return false
		}
	}

	fxAttemptGuard.Lock()
	defer fxAttemptGuard.Unlock()
	return time.Since(fxLastAttempt) >= fxRefreshInterval
}

// refreshExchangeRates fetches and stores. Concurrent callers collapse onto
// one request: whoever holds the lock does the work, the rest return.
func refreshExchangeRates(ctx context.Context) error {
	if !fxRefresh.TryLock() {
		return nil
	}
	defer fxRefresh.Unlock()

	fxAttemptGuard.Lock()
	fxLastAttempt = time.Now()
	fxAttemptGuard.Unlock()

	rates, err := fetchCBKRates(ctx)
	if err != nil {
		return err
	}
	if len(rates) == 0 {
		return fmt.Errorf("CBK returned no usable rate for any tracked currency")
	}

	if err := storeRates(rates); err != nil {
		return err
	}

	for _, rate := range rates {
		slog.Info("Exchange rate updated from CBK",
			"currency", rate.Currency, "rate_date", rate.RateDate, "kes_per_unit", rate.KESPerUnit)
	}
	return nil
}

func storeRates(rates []models.ExchangeRate) error {
	// A rate for a date never changes once published, so re-fetching the same
	// day is a no-op rather than a duplicate.
	return DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "currency"}, {Name: "rate_date"}},
		DoNothing: true,
	}).Create(&rates).Error
}

/* ---- The CBK request ---- */

// cbkPayload is the DataTables response the endpoint returns. Cells arrive as
// strings today; decoding them loosely means a column switching to a JSON
// number does not break the read.
type cbkPayload struct {
	Data [][]any `json:"data"`
}

func fetchCBKRates(ctx context.Context) ([]models.ExchangeRate, error) {
	body, err := postCBK(ctx)
	if err != nil {
		return nil, err
	}

	var payload cbkPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		// WordPress answers an unrecognised action with a bare "0" or "1", so a
		// decode failure usually means the endpoint contract moved.
		return nil, fmt.Errorf("CBK response was not the expected JSON table: %w", err)
	}
	if len(payload.Data) == 0 {
		return nil, fmt.Errorf("CBK returned no rows")
	}

	return extractRates(payload.Data), nil
}

func postCBK(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, fxRequestTimeout)
	defer cancel()

	request, err := http.NewRequestWithContext(
		ctx, http.MethodPost, cbkEndpoint, strings.NewReader(cbkForm().Encode()))
	if err != nil {
		return nil, err
	}

	// The endpoint answers the page's own XHR. Identifying as that request is
	// what gets a JSON table back rather than the WordPress fallback.
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	request.Header.Set("X-Requested-With", "XMLHttpRequest")
	request.Header.Set("Accept", "application/json, text/javascript, */*; q=0.01")
	request.Header.Set("Referer", FXSourceURL)
	request.Header.Set("User-Agent",
		"SalaamFundManagement/1.0 (+treasury system; contact: operations@salaaminvestments.com)")

	response, err := fxClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("CBK returned HTTP %d", response.StatusCode)
	}

	// Bounded read: the expected payload is a few kilobytes.
	return io.ReadAll(io.LimitReader(response.Body, 1<<20))
}

// cbkForm builds the DataTables request: newest first, enough rows to cover
// every currency over several business days.
func cbkForm() url.Values {
	form := url.Values{}
	form.Set("draw", "1")
	form.Set("start", "0")
	form.Set("length", strconv.Itoa(cbkRowsFetched))

	for i, name := range cbkColumns {
		prefix := fmt.Sprintf("columns[%d]", i)
		form.Set(prefix+"[data]", strconv.Itoa(i))
		form.Set(prefix+"[name]", name)
		form.Set(prefix+"[searchable]", "true")
		form.Set(prefix+"[orderable]", "true")
		form.Set(prefix+"[search][value]", "")
		form.Set(prefix+"[search][regex]", "false")
	}

	form.Set("order[0][column]", "0") // date
	form.Set("order[0][dir]", "desc")
	form.Set("search[value]", "")
	form.Set("search[regex]", "false")
	return form
}

/* ---- Parsing and validation ---- */

// extractRates walks the rows newest-first and keeps the first row that
// matches each tracked currency, which is therefore that currency's most
// recently published rate. A row that fails any check is skipped and logged
// rather than guessed at.
func extractRates(rows [][]any) []models.ExchangeRate {
	byLabel := make(map[string]trackedCurrency, len(trackedCurrencies))
	for _, tracked := range trackedCurrencies {
		byLabel[tracked.CBKLabel] = tracked
	}

	found := make(map[string]models.ExchangeRate, len(trackedCurrencies))
	now := time.Now()

	for _, row := range rows {
		if len(row) < len(cbkColumns) {
			continue
		}

		// The label is the structural check. We asked for these columns in this
		// order; if the table is reshaped, the value here stops being a
		// currency name and nothing is accepted.
		label := strings.TrimSpace(cell(row[1]))
		tracked, wanted := byLabel[label]
		if !wanted {
			continue
		}
		if _, already := found[tracked.Code]; already {
			continue // rows arrive newest first, so the first is the one we want
		}

		rateDate, err := time.Parse(cbkDateLayout, strings.TrimSpace(cell(row[0])))
		if err != nil {
			slog.Warn("Skipping CBK row with an unparseable date",
				"currency", label, "value", cell(row[0]))
			continue
		}
		// A rate dated in the future is a parse landing on the wrong field.
		if rateDate.After(now.AddDate(0, 0, 1)) {
			slog.Warn("Skipping CBK row dated in the future",
				"currency", label, "date", rateDate.Format(dateLayout))
			continue
		}

		value, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(cell(row[2])), ",", ""), 64)
		if err != nil {
			slog.Warn("Skipping CBK row with an unparseable rate",
				"currency", label, "value", cell(row[2]))
			continue
		}
		if value < tracked.Min || value > tracked.Max {
			slog.Error("Rejecting an implausible CBK rate — the table shape may have changed",
				"currency", tracked.Code, "value", value,
				"expected_between", tracked.Min, "and", tracked.Max)
			continue
		}

		found[tracked.Code] = models.ExchangeRate{
			ID:          uuid.NewString(),
			Currency:    tracked.Code,
			RateDate:    rateDate.Format(dateLayout),
			KESPerUnit:  value,
			Source:      FXSourceName,
			SourceLabel: label,
			FetchedAt:   now,
		}
	}

	rates := make([]models.ExchangeRate, 0, len(found))
	for _, tracked := range trackedCurrencies {
		if rate, ok := found[tracked.Code]; ok {
			rates = append(rates, rate)
		} else {
			slog.Warn("CBK published no rate for a tracked currency in the rows read",
				"currency", tracked.Code, "label", tracked.CBKLabel)
		}
	}
	return rates
}

// cell renders one table cell, which arrives as a string today but need not.
func cell(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case nil:
		return ""
	default:
		return fmt.Sprint(typed)
	}
}

func ageInDays(rateDate string) int {
	published, err := time.Parse(dateLayout, normaliseDate(rateDate))
	if err != nil {
		return 0
	}
	return int(midnight(time.Now()).Sub(midnight(published)).Hours() / 24)
}
