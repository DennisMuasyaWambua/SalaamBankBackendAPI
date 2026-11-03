package models

import "time"

/* ---- Business calendars -------------------------------------------------
   What counts as a working day, and how long after a trade the money
   actually moves. Phase 1 of docs/PHASE_3_4_SPEC.md.

   Needed before anything in Phase 3 can be built honestly: the guide's rule
   that holdings run on trade date while cash runs on settlement date has no
   meaning without a settlement date, and "contract notes by the end of the
   next trading day" (CoB reg 14) has no meaning without knowing which day
   that is. Both are data rather than arithmetic in code, because Kenyan
   public holidays are gazetted — sometimes at a few days' notice — and a
   settlement cycle is a market convention that changes. */

// HolidayCalendar is one market's or country's working week.
type HolidayCalendar struct {
	Code string `gorm:"size:20;primaryKey" json:"code"`
	Name string `gorm:"size:120;not null" json:"name"`
	// Every date in this system is a Nairobi date. Held per calendar anyway,
	// so a future global holding is not forced through a Kenyan clock.
	Timezone string `gorm:"size:40;not null;default:'Africa/Nairobi'" json:"timezone"`
	// Which weekdays are not working days, as a bitmask over time.Weekday:
	// bit 0 Sunday through bit 6 Saturday. 65 = Sunday + Saturday, which is
	// the Kenyan working week. A mask rather than a boolean because the
	// Gulf counterparties this book deals with keep a Friday-Saturday week,
	// and that is a data change here rather than a code change.
	WeekendMask int  `gorm:"not null;default:65" json:"weekend_mask"`
	Active      bool `gorm:"not null;default:true" json:"active"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	Holidays []HolidayDate `gorm:"foreignKey:CalendarCode" json:"holidays,omitempty"`
}

// Weekend reports whether a weekday falls outside this calendar's working
// week.
func (c HolidayCalendar) Weekend(day time.Weekday) bool {
	return c.WeekendMask&(1<<uint(day)) != 0
}

// HolidayDate is one non-working day. Gazetted holidays move, and a holiday
// declared for one year is not a holiday the next, so these are dated rather
// than recurring rules.
type HolidayDate struct {
	CalendarCode string `gorm:"size:20;primaryKey" json:"calendar_code"`
	HolidayDate  string `gorm:"type:date;primaryKey" json:"holiday_date"`
	Description  string `gorm:"size:160;not null" json:"description"`
	// Whether this was gazetted by notice rather than being a fixed annual
	// date — worth knowing when somebody asks why a settlement slipped.
	Gazetted        bool      `gorm:"not null;default:false" json:"gazetted"`
	CreatedByUserID int64     `json:"created_by_user_id"`
	CreatedAt       time.Time `json:"created_at"`
}

// SettlementRule is how many business days after the trade the cash and the
// security actually change hands, per asset class and market.
//
// Effective-dated rather than a single current figure: a cycle that changed
// in the past must still produce the right settlement date for a trade dated
// before the change, or every historical reconciliation moves.
type SettlementRule struct {
	ID string `gorm:"type:char(36);primaryKey" json:"id"`
	// The firm's own asset-class code — see the note in market_data.go on why
	// this follows the existing register rather than a taxonomy of its own.
	AssetClassCode string  `gorm:"size:20;not null;index:idx_settlement_lookup" json:"asset_class_code"`
	MarketCode     string  `gorm:"size:20;not null;default:'OTC';index:idx_settlement_lookup" json:"market_code"`
	SettlementDays int     `gorm:"not null;default:0" json:"settlement_days"`
	CalendarCode   string  `gorm:"size:20;not null;default:'KE'" json:"calendar_code"`
	EffectiveFrom  string  `gorm:"type:date;not null;index:idx_settlement_lookup" json:"effective_from"`
	EffectiveTo    *string `gorm:"type:date" json:"effective_to"`
	Notes          string  `gorm:"type:text" json:"notes"`

	CreatedByUserID int64     `json:"created_by_user_id"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}
