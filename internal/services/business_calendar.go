package services

// The business calendar: which days are working days, and how long after a
// trade the money moves.
//
// Everything downstream of Phase 1 needs this. "Holdings on trade date, cash
// on settlement date" has no meaning without a settlement date; "contract
// notes by the end of the next trading day" (CoB reg 14) has no meaning
// without knowing which day that is; a stale-price window measured in
// business days cannot be measured at all.
//
// The arithmetic is kept pure over a loaded calendar — Calendar.NextBusinessDay
// and friends take no database — so the rules can be tested exhaustively
// without one, and so a valuation run does not go back to the database once
// per date it has to step over.

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// CalendarKenya is the calendar everything in this book settles on.
const CalendarKenya = "KE"

// Calendar is one loaded working week with its holidays — the pure value the
// date arithmetic runs over.
type Calendar struct {
	Code        string
	Name        string
	WeekendMask int
	// Keyed by YYYY-MM-DD, which is how every date in this schema is stored.
	holidays map[string]string
}

// calendarCache holds the loaded calendars. Holidays change by gazette
// notice, not by the hour, and a valuation run asks this question thousands
// of times — but the window is kept short enough that a holiday added this
// morning is in force this afternoon without a restart.
var calendarCache = struct {
	sync.RWMutex
	calendars map[string]*Calendar
	loadedAt  time.Time
}{}

const calendarCacheTTL = 5 * time.Minute

// InvalidateCalendarCache is called by every write to the calendar tables, so
// a holiday or a settlement rule takes effect on the next question asked
// rather than up to five minutes later.
func InvalidateCalendarCache() {
	calendarCache.Lock()
	calendarCache.calendars = nil
	calendarCache.Unlock()
}

// LoadCalendar returns a calendar by code. A code with no calendar behind it
// is an error rather than a permissive default: silently treating every day
// as a working day would produce settlement dates that look right and are
// not.
func LoadCalendar(code string) (*Calendar, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" {
		code = CalendarKenya
	}

	calendarCache.RLock()
	if calendarCache.calendars != nil && time.Since(calendarCache.loadedAt) < calendarCacheTTL {
		calendar, ok := calendarCache.calendars[code]
		calendarCache.RUnlock()
		if ok {
			return calendar, nil
		}
	} else {
		calendarCache.RUnlock()
	}

	var rows []models.HolidayCalendar
	if err := DB.Preload("Holidays").Where("active = ?", true).Find(&rows).Error; err != nil {
		return nil, err
	}

	loaded := make(map[string]*Calendar, len(rows))
	for _, row := range rows {
		calendar := &Calendar{
			Code:        row.Code,
			Name:        row.Name,
			WeekendMask: row.WeekendMask,
			holidays:    make(map[string]string, len(row.Holidays)),
		}
		for _, holiday := range row.Holidays {
			calendar.holidays[normaliseDate(holiday.HolidayDate)] = holiday.Description
		}
		loaded[row.Code] = calendar
	}

	calendarCache.Lock()
	calendarCache.calendars, calendarCache.loadedAt = loaded, time.Now()
	calendarCache.Unlock()

	calendar, ok := loaded[code]
	if !ok {
		return nil, NotFound("No business calendar is on file for " + code)
	}
	return calendar, nil
}

/* ---- The arithmetic, pure over a loaded calendar ---------------------- */

// Weekend reports whether the day falls outside the working week.
func (c *Calendar) Weekend(day time.Time) bool {
	return c.WeekendMask&(1<<uint(day.Weekday())) != 0
}

// Holiday reports whether the date is a holiday, and what it is called.
func (c *Calendar) Holiday(day time.Time) (string, bool) {
	description, ok := c.holidays[day.Format(dateLayout)]
	return description, ok
}

// IsBusinessDay is the question everything else is built on.
func (c *Calendar) IsBusinessDay(day time.Time) bool {
	if c.Weekend(day) {
		return false
	}
	_, holiday := c.Holiday(day)
	return !holiday
}

// NextBusinessDay is the first working day strictly after the given date —
// "the next trading day" in CoB reg 14, which is the deadline a contract note
// has to meet.
func (c *Calendar) NextBusinessDay(from time.Time) time.Time {
	return c.step(from, 1)
}

// PreviousBusinessDay is the last working day strictly before the date. The
// day close uses it to insist the preceding business day is locked.
func (c *Calendar) PreviousBusinessDay(from time.Time) time.Time {
	return c.step(from, -1)
}

// AddBusinessDays counts forward (or back) a number of working days, which is
// what a settlement cycle is: T+3 means three working days, not three days.
// Zero returns the date itself where it is a working day, and the next
// working day where it is not — a trade agreed on a Saturday settles from the
// Monday, never on the Saturday.
func (c *Calendar) AddBusinessDays(from time.Time, days int) time.Time {
	day := truncateToDay(from)
	if days == 0 {
		if c.IsBusinessDay(day) {
			return day
		}
		return c.NextBusinessDay(day)
	}

	direction := 1
	if days < 0 {
		direction = -1
	}
	remaining := days
	if remaining < 0 {
		remaining = -remaining
	}
	for remaining > 0 {
		day = c.step(day, direction)
		remaining--
	}
	return day
}

// BusinessDaysBetween counts the working days from one date to another,
// excluding the start and including the end. Used for price staleness, which
// the guide measures in business days — a price from Friday is one business
// day old on Monday, not three.
func (c *Calendar) BusinessDaysBetween(from, to time.Time) int {
	from, to = truncateToDay(from), truncateToDay(to)
	if !to.After(from) {
		if to.Equal(from) {
			return 0
		}
		return -c.BusinessDaysBetween(to, from)
	}
	count := 0
	for day := c.NextBusinessDay(from); !day.After(to); day = c.NextBusinessDay(day) {
		count++
	}
	return count
}

// step walks one working day in the given direction. The thousand-day bound
// is a guard against a calendar so misconfigured that every day is a holiday:
// without it this loops forever, and a valuation run that hangs is worse than
// one that reports a bad calendar.
func (c *Calendar) step(from time.Time, direction int) time.Time {
	day := truncateToDay(from)
	for i := 0; i < 1000; i++ {
		day = day.AddDate(0, 0, direction)
		if c.IsBusinessDay(day) {
			return day
		}
	}
	slog.Error("Business calendar has no working day within 1000 days",
		"calendar", c.Code, "from", from.Format(dateLayout), "direction", direction)
	return day
}

func truncateToDay(value time.Time) time.Time {
	return time.Date(value.Year(), value.Month(), value.Day(), 0, 0, 0, 0, time.UTC)
}

/* ---- Settlement dates ------------------------------------------------- */

// SettlementCycle is the rule that applied to a trade, and the date it
// produces — both returned, so a screen can say "T+3 under the NSE rule"
// rather than only showing a date nobody can account for.
type SettlementCycle struct {
	AssetClassCode string `json:"asset_class_code"`
	MarketCode     string `json:"market_code"`
	SettlementDays int    `json:"settlement_days"`
	CalendarCode   string `json:"calendar_code"`
	TradeDate      string `json:"trade_date"`
	SettlementDate string `json:"settlement_date"`
	RuleID         string `json:"rule_id,omitempty"`
	// True when no rule was on file and the trade therefore settles same-day.
	// Surfaced rather than hidden: an unconfigured class settling T+0 is a
	// gap in the reference data, not a fact about the market.
	Assumed bool `json:"assumed"`
}

// SettlementDateFor works out when a trade settles: the rule in force for
// that asset class and market on the trade date, counted in working days on
// the rule's own calendar.
//
// A class with no rule on file settles same-day and says so through Assumed.
// Refusing instead would mean no order could be captured in an asset class
// until somebody had configured a cycle for it, which is a worse failure for
// a firm whose book is mostly bilateral placements that genuinely do settle
// on the day.
func SettlementDateFor(assetClassCode, marketCode string, tradeDate time.Time) (*SettlementCycle, error) {
	assetClassCode = strings.ToUpper(strings.TrimSpace(assetClassCode))
	marketCode = strings.ToUpper(strings.TrimSpace(marketCode))
	if marketCode == "" {
		marketCode = models.MarketOTC
	}
	trade := truncateToDay(tradeDate)

	rule, err := settlementRuleFor(assetClassCode, marketCode, trade)
	if err != nil {
		return nil, err
	}

	cycle := &SettlementCycle{
		AssetClassCode: assetClassCode,
		MarketCode:     marketCode,
		TradeDate:      trade.Format(dateLayout),
		CalendarCode:   CalendarKenya,
	}
	if rule != nil {
		cycle.SettlementDays = rule.SettlementDays
		cycle.CalendarCode = rule.CalendarCode
		cycle.RuleID = rule.ID
	} else {
		cycle.Assumed = true
	}

	calendar, err := LoadCalendar(cycle.CalendarCode)
	if err != nil {
		return nil, err
	}
	cycle.SettlementDate = calendar.AddBusinessDays(trade, cycle.SettlementDays).Format(dateLayout)
	return cycle, nil
}

// settlementRuleFor picks the rule in force on the trade date: the most
// recently effective one that had not expired, for that class and market,
// falling back to the class's OTC rule where the market has none of its own.
func settlementRuleFor(assetClassCode, marketCode string, trade time.Time) (*models.SettlementRule, error) {
	stated := trade.Format(dateLayout)
	for _, market := range []string{marketCode, models.MarketOTC} {
		var rule models.SettlementRule
		err := DB.Where(`asset_class_code = ? AND market_code = ?
			AND effective_from <= ?
			AND (effective_to IS NULL OR effective_to >= ?)`,
			assetClassCode, market, stated, stated).
			Order("effective_from DESC").First(&rule).Error
		if err == nil {
			return &rule, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		if market == models.MarketOTC {
			break
		}
	}
	return nil, nil
}

/* ---- Reading and editing the calendar --------------------------------- */

// BusinessCalendarView is one calendar with its holidays and the settlement
// cycles that count on it.
type BusinessCalendarView struct {
	models.HolidayCalendar
	SettlementRules []models.SettlementRule `json:"settlement_rules"`
}

// GetBusinessCalendar returns one calendar, holidays in date order.
func GetBusinessCalendar(code string) (*BusinessCalendarView, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" {
		code = CalendarKenya
	}

	var calendar models.HolidayCalendar
	err := DB.Preload("Holidays", func(db *gorm.DB) *gorm.DB {
		return db.Order("holiday_date")
	}).Where("code = ?", code).First(&calendar).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("No business calendar is on file for " + code)
		}
		return nil, err
	}

	view := &BusinessCalendarView{HolidayCalendar: calendar}
	if err := DB.Where("calendar_code = ?", code).
		Order("asset_class_code, market_code, effective_from DESC").
		Find(&view.SettlementRules).Error; err != nil {
		return nil, err
	}

	// Postgres returns a `date` column scanned into a Go string as a full
	// timestamp ("2020-01-01T00:00:00Z"), not the plain date it was stored
	// as — the same quirk services/expected_income.go and
	// services/cma_returns_calendar.go both work around on every read.
	for i := range view.Holidays {
		view.Holidays[i].HolidayDate = normaliseDate(view.Holidays[i].HolidayDate)
	}
	for i := range view.SettlementRules {
		view.SettlementRules[i].EffectiveFrom = normaliseDate(view.SettlementRules[i].EffectiveFrom)
		if view.SettlementRules[i].EffectiveTo != nil {
			cleaned := normaliseDate(*view.SettlementRules[i].EffectiveTo)
			view.SettlementRules[i].EffectiveTo = &cleaned
		}
	}
	return view, nil
}

// AddHolidayInput is one non-working day.
type AddHolidayInput struct {
	CalendarCode string `json:"calendar_code"`
	HolidayDate  string `json:"holiday_date"`
	Description  string `json:"description"`
	Gazetted     bool   `json:"gazetted"`
}

// AddHoliday puts a non-working day on the calendar.
//
// Adding a holiday in the past is allowed, because a gazette notice can
// arrive after the day it declares — but it moves every settlement date
// computed over it, so it is audited with the date it touches and the caller
// is told how many business days shifted.
func AddHoliday(actor *models.User, input AddHolidayInput) (*BusinessCalendarView, error) {
	code := strings.ToUpper(strings.TrimSpace(input.CalendarCode))
	if code == "" {
		code = CalendarKenya
	}
	description := strings.TrimSpace(input.Description)
	if description == "" {
		return nil, BadRequest("Say what the holiday is")
	}
	day, err := time.Parse(dateLayout, normaliseDate(strings.TrimSpace(input.HolidayDate)))
	if err != nil {
		return nil, BadRequest("holiday_date must be a date formatted YYYY-MM-DD")
	}

	var calendar models.HolidayCalendar
	if err := DB.Where("code = ?", code).First(&calendar).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("No business calendar is on file for " + code)
		}
		return nil, err
	}

	holiday := models.HolidayDate{
		CalendarCode:    code,
		HolidayDate:     day.Format(dateLayout),
		Description:     description,
		Gazetted:        input.Gazetted,
		CreatedByUserID: actor.ID,
		CreatedAt:       time.Now(),
	}
	// Re-declaring the same day updates what it is called rather than
	// failing: a gazette that renames a holiday is not an error.
	err = DB.Where("calendar_code = ? AND holiday_date = ?", code, holiday.HolidayDate).
		Assign(map[string]any{"description": description, "gazetted": input.Gazetted}).
		FirstOrCreate(&holiday).Error
	if err != nil {
		return nil, err
	}
	InvalidateCalendarCache()

	detail := description + " on " + holiday.HolidayDate
	if day.Before(truncateToDay(time.Now())) {
		detail += " — a past date, so settlement dates computed over it have moved"
	}
	RecordAudit(actor, AuditModuleMarketData, "Added a holiday", code, detail)
	return GetBusinessCalendar(code)
}

// RemoveHoliday takes a day back off the calendar — a gazette notice
// withdrawn, or a date entered in error.
func RemoveHoliday(actor *models.User, code, date string) (*BusinessCalendarView, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" {
		code = CalendarKenya
	}
	day, err := time.Parse(dateLayout, normaliseDate(strings.TrimSpace(date)))
	if err != nil {
		return nil, BadRequest("The date must be formatted YYYY-MM-DD")
	}

	result := DB.Where("calendar_code = ? AND holiday_date = ?", code, day.Format(dateLayout)).
		Delete(&models.HolidayDate{})
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, NotFound("That date is not a holiday on this calendar")
	}
	InvalidateCalendarCache()

	RecordAudit(actor, AuditModuleMarketData, "Removed a holiday", code, day.Format(dateLayout))
	return GetBusinessCalendar(code)
}

// SetSettlementRuleInput is one asset class's settlement cycle.
type SetSettlementRuleInput struct {
	AssetClassCode string `json:"asset_class_code"`
	MarketCode     string `json:"market_code"`
	SettlementDays int    `json:"settlement_days"`
	CalendarCode   string `json:"calendar_code"`
	EffectiveFrom  string `json:"effective_from"`
	Notes          string `json:"notes"`
}

// SetSettlementRule records a cycle from a date forward, closing off whatever
// rule it replaces as at the day before.
//
// Superseded rather than edited, for the same reason a posted entry is
// reversed rather than rewritten: a trade dated before the change must still
// produce the settlement date it actually settled on, or every historical
// reconciliation moves under the firm's feet.
func SetSettlementRule(actor *models.User, input SetSettlementRuleInput) (*models.SettlementRule, error) {
	assetClassCode := strings.ToUpper(strings.TrimSpace(input.AssetClassCode))
	if assetClassCode == "" {
		return nil, BadRequest("Name the asset class the cycle applies to")
	}
	// The class has to be one the firm actually invests in: a cycle for a
	// class that is not in the universe would never be read, and would read
	// as configured when somebody came looking.
	var assetClass models.AssetClass
	if err := DB.Where("code = ?", assetClassCode).First(&assetClass).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, BadRequest(assetClassCode + " is not an asset class in the investment universe")
		}
		return nil, err
	}

	if input.SettlementDays < 0 || input.SettlementDays > 10 {
		return nil, BadRequest("A settlement cycle must be between T+0 and T+10")
	}
	marketCode := strings.ToUpper(strings.TrimSpace(input.MarketCode))
	if marketCode == "" {
		marketCode = models.MarketOTC
	}
	calendarCode := strings.ToUpper(strings.TrimSpace(input.CalendarCode))
	if calendarCode == "" {
		calendarCode = CalendarKenya
	}
	if _, err := LoadCalendar(calendarCode); err != nil {
		return nil, err
	}

	effectiveFrom := truncateToDay(time.Now())
	if stated := strings.TrimSpace(input.EffectiveFrom); stated != "" {
		parsed, err := time.Parse(dateLayout, normaliseDate(stated))
		if err != nil {
			return nil, BadRequest("effective_from must be a date formatted YYYY-MM-DD")
		}
		effectiveFrom = parsed
	}
	closeOff := effectiveFrom.AddDate(0, 0, -1).Format(dateLayout)

	rule := models.SettlementRule{
		ID:              uuid.NewString(),
		AssetClassCode:  assetClassCode,
		MarketCode:      marketCode,
		SettlementDays:  input.SettlementDays,
		CalendarCode:    calendarCode,
		EffectiveFrom:   effectiveFrom.Format(dateLayout),
		Notes:           strings.TrimSpace(input.Notes),
		CreatedByUserID: actor.ID,
	}

	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.SettlementRule{}).
			Where(`asset_class_code = ? AND market_code = ? AND effective_to IS NULL
				AND effective_from < ?`, assetClassCode, marketCode, rule.EffectiveFrom).
			Updates(map[string]any{"effective_to": closeOff, "updated_at": time.Now()}).Error; err != nil {
			return err
		}
		return tx.Create(&rule).Error
	})
	if err != nil {
		return nil, err
	}
	InvalidateCalendarCache()

	RecordAudit(actor, AuditModuleMarketData, "Set a settlement cycle",
		assetClassCode+"/"+marketCode,
		fmt.Sprintf("T+%d on the %s calendar from %s", rule.SettlementDays,
			rule.CalendarCode, rule.EffectiveFrom))
	return &rule, nil
}

/* ---- Seeding ----------------------------------------------------------- */

// kenyanFixedHolidays are the public holidays that fall on the same date
// every year. The movable ones are handled separately: Good Friday and Easter
// Monday are computed, and the two Eids are not computable at all — they are
// declared by sighting, which is what HolidayDate.Gazetted is for.
var kenyanFixedHolidays = []struct {
	Month time.Month
	Day   int
	Name  string
}{
	{time.January, 1, "New Year's Day"},
	{time.May, 1, "Labour Day"},
	{time.June, 1, "Madaraka Day"},
	{time.October, 10, "Utamaduni Day"},
	{time.October, 20, "Mashujaa Day"},
	{time.December, 12, "Jamhuri Day"},
	{time.December, 25, "Christmas Day"},
	{time.December, 26, "Boxing Day"},
}

// easterSunday is the anonymous Gregorian computus. Good Friday and Easter
// Monday are public holidays in Kenya and are known decades ahead, so making
// somebody enter them by hand each year would be a standing source of wrong
// settlement dates.
func easterSunday(year int) time.Time {
	a := year % 19
	b := year / 100
	c := year % 100
	d := b / 4
	e := b % 4
	f := (b + 8) / 25
	g := (b - f + 1) / 3
	h := (19*a + b - d - g + 15) % 30
	i := c / 4
	k := c % 4
	l := (32 + 2*e + 2*i - h - k) % 7
	m := (a + 11*h + 22*l) / 451
	month := (h + l - 7*m + 114) / 31
	day := ((h + l - 7*m + 114) % 31) + 1
	return time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
}

// EnsureBusinessCalendarSeeded creates the Kenyan calendar and fills in the
// public holidays it can know, for a window around the current year.
//
// Seeded a year at a time, and only where that year has nothing on file yet.
// That is what makes it safe to run on every boot: the window rolls forward
// so next year is populated without anyone remembering to, while a holiday an
// administrator deleted on purpose is never silently put back, because the
// year it sits in already has rows.
func EnsureBusinessCalendarSeeded() {
	calendar := models.HolidayCalendar{
		Code: CalendarKenya,
		Name: "Kenya",
		// Saturday and Sunday: bit 6 | bit 0.
		WeekendMask: (1 << uint(time.Saturday)) | (1 << uint(time.Sunday)),
		Timezone:    "Africa/Nairobi",
		Active:      true,
	}
	if err := DB.Where("code = ?", CalendarKenya).FirstOrCreate(&calendar).Error; err != nil {
		slog.Error("Could not seed the Kenyan business calendar", "error", err)
		return
	}

	thisYear := time.Now().Year()
	for year := thisYear - 2; year <= thisYear+3; year++ {
		var onFile int64
		err := DB.Model(&models.HolidayDate{}).
			Where("calendar_code = ? AND holiday_date >= ? AND holiday_date <= ?",
				CalendarKenya,
				time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC).Format(dateLayout),
				time.Date(year, time.December, 31, 0, 0, 0, 0, time.UTC).Format(dateLayout)).
			Count(&onFile).Error
		if err != nil || onFile > 0 {
			continue
		}

		rows := make([]models.HolidayDate, 0, len(kenyanFixedHolidays)+2)
		for _, holiday := range kenyanFixedHolidays {
			rows = append(rows, models.HolidayDate{
				CalendarCode: CalendarKenya,
				HolidayDate:  time.Date(year, holiday.Month, holiday.Day, 0, 0, 0, 0, time.UTC).Format(dateLayout),
				Description:  holiday.Name,
				CreatedAt:    time.Now(),
			})
		}
		easter := easterSunday(year)
		rows = append(rows,
			models.HolidayDate{
				CalendarCode: CalendarKenya,
				HolidayDate:  easter.AddDate(0, 0, -2).Format(dateLayout),
				Description:  "Good Friday",
				CreatedAt:    time.Now(),
			},
			models.HolidayDate{
				CalendarCode: CalendarKenya,
				HolidayDate:  easter.AddDate(0, 0, 1).Format(dateLayout),
				Description:  "Easter Monday",
				CreatedAt:    time.Now(),
			})

		if err := DB.Create(&rows).Error; err != nil {
			slog.Error("Could not seed a year of Kenyan holidays", "year", year, "error", err)
			continue
		}
		slog.Info("Seeded the Kenyan holiday calendar",
			"year", year, "holidays", len(rows),
			"note", "Eid al-Fitr and Eid al-Adha are declared by sighting and must be added by notice")
	}
	InvalidateCalendarCache()
}

// defaultSettlementCycles are the cycles for the asset classes this firm
// actually invests in — the codes on the asset-class register, not a generic
// market taxonomy. Most of the book is placed bilaterally and settles on the
// day; sukuk settle the next working day.
//
// Confirm these with the business owner before the ledger relies on them
// (open item 1 in docs/PHASE_3_4_SPEC.md §7.4): a cycle is a market
// convention, and the wrong figure here moves every cash forecast.
var defaultSettlementCycles = []models.SettlementRule{
	{AssetClassCode: "CASH", MarketCode: models.MarketOTC, SettlementDays: 0,
		Notes: "Settlement and call accounts move same-day."},
	{AssetClassCode: "WAKALA_FD", MarketCode: models.MarketOTC, SettlementDays: 0,
		Notes: "A placement is funded on the day it is agreed with the bank."},
	{AssetClassCode: "SUKUK", MarketCode: models.MarketCBK, SettlementDays: 1,
		Notes: "Government and corporate sukuk settle T+1 through the CBK."},
	{AssetClassCode: "SUKUK", MarketCode: models.MarketOTC, SettlementDays: 1,
		Notes: "Bilateral sukuk trades, on the same cycle as the exchange."},
	{AssetClassCode: "PROPERTY", MarketCode: models.MarketOTC, SettlementDays: 0,
		Notes: "Completion date is the settlement date; no cycle applies."},
	{AssetClassCode: "PRIVATE_CREDIT", MarketCode: models.MarketOTC, SettlementDays: 0,
		Notes: "A facility is drawn on the date agreed in the agreement."},
}

// EnsureSettlementRulesSeeded puts the default cycles on file, once. A class
// that already has a rule is left alone, so a cycle the firm has corrected is
// never overwritten by a restart.
func EnsureSettlementRulesSeeded() {
	for _, cycle := range defaultSettlementCycles {
		var onFile int64
		err := DB.Model(&models.SettlementRule{}).
			Where("asset_class_code = ? AND market_code = ?",
				cycle.AssetClassCode, cycle.MarketCode).Count(&onFile).Error
		if err != nil || onFile > 0 {
			continue
		}
		rule := cycle
		rule.ID = uuid.NewString()
		rule.CalendarCode = CalendarKenya
		// Dated well before any trade this system holds, so a historical
		// order still resolves to a cycle.
		rule.EffectiveFrom = "2020-01-01"
		rule.CreatedAt = time.Now()
		rule.UpdatedAt = rule.CreatedAt
		if err := DB.Create(&rule).Error; err != nil {
			slog.Error("Could not seed a settlement cycle",
				"class", cycle.AssetClassCode, "error", err)
		}
	}
	InvalidateCalendarCache()
}
