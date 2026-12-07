package services

// Firm-wide switches an administrator changes without a release.
//
// Two exist, both from the v8 template's Administration page:
//
//	maker_checker_enabled  whether every journal waits for a second person.
//	                       Off by default, at the business's choice; when off
//	                       a journal posts the moment it is captured, and the
//	                       exceptions list says so (as the template does).
//	figures_source         where AUM and cash are read from. "legacy" is the
//	                       placement-amount book the system ran on before the
//	                       ledger took over; "ledger" reads posted journal
//	                       lines only. Flipped by an administrator once the
//	                       ledger-parity report has been reviewed, and can be
//	                       flipped back.

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	SettingMakerChecker  = "maker_checker_enabled"
	SettingFiguresSource = "figures_source"
	// SettingProfitAutoReceive decides whether the daily profit monitor also
	// moves the cash in (accrue and receive, as it always has) or only
	// accrues, leaving the receipt to be recorded when the custodian's money
	// actually lands. Defaults to on, which is the behaviour before the two
	// were separable.
	SettingProfitAutoReceive = "profit_auto_receive"
	// SettingProfitAutoPush is the monitor's own master switch — off skips
	// every placement entirely, accrual included, regardless of
	// SettingProfitAutoReceive or any one portfolio's own
	// Portfolio.AutoProfitEnabled. Defaults to on. Turned off firm-wide to
	// step every placement through by hand (see AutoPushFixedDepositProfit);
	// a single portfolio just cut over is the narrower version of the same
	// need, and uses its own flag instead of this one.
	SettingProfitAutoPush = "profit_auto_push_enabled"

	FiguresSourceLegacy = "legacy"
	FiguresSourceLedger = "ledger"
)

// settingDefaults is what a setting reads as before anyone has changed it.
var settingDefaults = map[string]string{
	SettingMakerChecker:      "false",
	SettingFiguresSource:     FiguresSourceLegacy,
	SettingProfitAutoReceive: "true",
	SettingProfitAutoPush:    "true",
}

// SystemSettings is the settings as the Administration page shows them.
type SystemSettings struct {
	MakerCheckerEnabled bool   `json:"maker_checker_enabled"`
	FiguresSource       string `json:"figures_source"`
	ProfitAutoReceive   bool   `json:"profit_auto_receive"`
	ProfitAutoPush      bool   `json:"profit_auto_push_enabled"`
}

// UpdateSystemSettingsInput changes whichever settings are given; a nil
// field is left as it is.
type UpdateSystemSettingsInput struct {
	MakerCheckerEnabled *bool   `json:"maker_checker_enabled"`
	FiguresSource       *string `json:"figures_source"`
	ProfitAutoReceive   *bool   `json:"profit_auto_receive"`
	ProfitAutoPush      *bool   `json:"profit_auto_push_enabled"`
}

func settingValue(db *gorm.DB, key string) string {
	var setting models.SystemSetting
	err := db.Where("key = ?", key).First(&setting).Error
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			// A settings read that fails falls back to the default rather
			// than failing the posting that asked for it.
			return settingDefaults[key]
		}
		return settingDefaults[key]
	}
	return setting.Value
}

// MakerCheckerEnabled reports whether journals wait for a second person.
func MakerCheckerEnabled() bool {
	return makerCheckerEnabledTx(DB)
}

func makerCheckerEnabledTx(db *gorm.DB) bool {
	enabled, err := strconv.ParseBool(settingValue(db, SettingMakerChecker))
	return err == nil && enabled
}

// ProfitAutoReceiveEnabled reports whether the monitor receives profit into
// cash as well as accruing it.
func ProfitAutoReceiveEnabled() bool {
	enabled, err := strconv.ParseBool(settingValue(DB, SettingProfitAutoReceive))
	return err != nil || enabled
}

// ProfitAutoPushEnabled reports whether the monitor runs at all. Off leaves
// every placement exactly where it stands until accrued or received by
// hand — see AutoPushFixedDepositProfit.
func ProfitAutoPushEnabled() bool {
	enabled, err := strconv.ParseBool(settingValue(DB, SettingProfitAutoPush))
	return err != nil || enabled
}

// LedgerIsBookOfRecord reports whether AUM and cash are read from the ledger.
func LedgerIsBookOfRecord() bool {
	return settingValue(DB, SettingFiguresSource) == FiguresSourceLedger
}

// GetSystemSettings reads every setting.
func GetSystemSettings() SystemSettings {
	return SystemSettings{
		MakerCheckerEnabled: MakerCheckerEnabled(),
		FiguresSource:       settingValue(DB, SettingFiguresSource),
		ProfitAutoReceive:   ProfitAutoReceiveEnabled(),
		ProfitAutoPush:      ProfitAutoPushEnabled(),
	}
}

// UpdateSystemSettings changes the settings given and records each change on
// the audit trail.
func UpdateSystemSettings(actor *models.User, input UpdateSystemSettingsInput) (SystemSettings, error) {
	changes := map[string]string{}
	if input.MakerCheckerEnabled != nil {
		changes[SettingMakerChecker] = strconv.FormatBool(*input.MakerCheckerEnabled)
	}
	if input.ProfitAutoReceive != nil {
		changes[SettingProfitAutoReceive] = strconv.FormatBool(*input.ProfitAutoReceive)
	}
	if input.ProfitAutoPush != nil {
		changes[SettingProfitAutoPush] = strconv.FormatBool(*input.ProfitAutoPush)
	}
	if input.FiguresSource != nil {
		source := strings.ToLower(strings.TrimSpace(*input.FiguresSource))
		if source != FiguresSourceLegacy && source != FiguresSourceLedger {
			return SystemSettings{}, BadRequest("Figures source must be legacy or ledger")
		}
		changes[SettingFiguresSource] = source
	}
	if len(changes) == 0 {
		return GetSystemSettings(), nil
	}

	now := time.Now()
	for key, value := range changes {
		before := settingValue(DB, key)
		if before == value {
			continue
		}
		setting := models.SystemSetting{Key: key, Value: value, UpdatedByID: &actor.ID, UpdatedAt: now}
		if err := DB.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "key"}},
			DoUpdates: clause.AssignmentColumns([]string{"value", "updated_by_id", "updated_at"}),
		}).Create(&setting).Error; err != nil {
			return SystemSettings{}, err
		}
		RecordAudit(actor, AuditModuleAdmin, "Changed system setting", key,
			fmt.Sprintf("%s → %s", before, value))
	}
	return GetSystemSettings(), nil
}
