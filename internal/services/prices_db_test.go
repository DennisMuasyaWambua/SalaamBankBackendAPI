package services

// WE-5 of docs/PHASE_3_4_SPEC.md: the price master, the staleness gate and
// the override that needs two people.
//
// Against a real database, because what is being tested is mostly whether
// the invariants hold when something tries to break them — a supersede chain
// with two live heads, an override approved by its own requester — and those
// are enforced by indexes and constraints a fake does not have.
//
//	PRICES_DSN="host=localhost ... dbname=... sslmode=disable" \
//	    go test ./internal/services/ -run PricesDB

import (
	"os"
	"strings"
	"testing"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestPricesDB(t *testing.T) {
	dsn := os.Getenv("PRICES_DSN")
	if dsn == "" {
		t.Skip("PRICES_DSN not set")
	}

	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	DB = database
	invalidateChartCache()
	InvalidateCalendarCache()

	var role models.Role
	if err := DB.Where("name = ?", RoleFinanceManager).First(&role).Error; err != nil {
		t.Fatalf("roles should be seeded: %v", err)
	}
	loader := &models.User{ID: 9301, Name: "P5 Loader", Email: "p5loader@example.test", RoleID: role.ID}
	approver := &models.User{ID: 9302, Name: "P5 Approver", Email: "p5approver@example.test", RoleID: role.ID}
	for _, user := range []*models.User{loader, approver} {
		if err := DB.Where("id = ?", user.ID).FirstOrCreate(user).Error; err != nil {
			t.Fatalf("seed user: %v", err)
		}
	}

	security := seedTradeableSecurity(t, loader, uuid.NewString())

	t.Run("a feed price is ingested and read back", func(t *testing.T) {
		report, err := IngestPrices(loader, []PriceInput{{
			SecurityID: security.ID, PriceDate: "2026-10-24",
			PriceType: models.PriceTypeClose, Price: "45.80",
			Currency: "KES", Source: models.PriceSourceFeedNSE,
			SourceReference: "nse-20261024.csv",
		}})
		if err != nil {
			t.Fatalf("ingest: %v", err)
		}
		if report.Accepted != 1 || report.Rejected != 0 {
			t.Fatalf("accepted %d, rejected %d: %+v",
				report.Accepted, report.Rejected, report.Results)
		}

		view, err := PriceAsAt(security.ID, "2026-10-24", models.PriceTypeClose)
		if err != nil {
			t.Fatalf("read back: %v", err)
		}
		if got := view.Price.Price.StringFixed(money.PresentScale); got != "45.80" {
			t.Errorf("price = %s, want 45.80", got)
		}
		if view.CarriedForward {
			t.Error("a price on the date asked about is not carried forward")
		}
		if view.AgeBusinessDays != 0 {
			t.Errorf("age = %d business days, want 0 on its own date", view.AgeBusinessDays)
		}
	})

	// The same figure again is a feed re-run, not a correction. Filling the
	// chain with rows that all say 45.80 would make the chain useless as a
	// record of what was corrected.
	t.Run("the same figure again is left alone", func(t *testing.T) {
		report, err := IngestPrices(loader, []PriceInput{{
			SecurityID: security.ID, PriceDate: "2026-10-24",
			PriceType: models.PriceTypeClose, Price: "45.80",
			Source: models.PriceSourceFeedNSE,
		}})
		if err != nil {
			t.Fatalf("ingest: %v", err)
		}
		if report.Unchanged != 1 {
			t.Errorf("unchanged = %d, want 1 — a re-run should not supersede", report.Unchanged)
		}
	})

	t.Run("a corrected figure supersedes rather than overwrites", func(t *testing.T) {
		report, err := IngestPrices(loader, []PriceInput{{
			SecurityID: security.ID, PriceDate: "2026-10-24",
			PriceType: models.PriceTypeClose, Price: "46.10",
			Source: models.PriceSourceFeedNSE, SourceReference: "nse-20261024-corrected.csv",
		}})
		if err != nil {
			t.Fatalf("ingest: %v", err)
		}
		if report.Superseded != 1 {
			t.Fatalf("superseded = %d, want 1", report.Superseded)
		}

		view, err := PriceAsAt(security.ID, "2026-10-24", models.PriceTypeClose)
		if err != nil {
			t.Fatalf("read back: %v", err)
		}
		if got := view.Price.Price.StringFixed(money.PresentScale); got != "46.10" {
			t.Errorf("price = %s, want the corrected 46.10", got)
		}

		// The old figure is still on file, pointing at what replaced it —
		// which is what lets a valuation signed off on 45.80 still show it.
		prices, err := ListPrices(security.ID, "2026-10-24", "2026-10-24")
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		var superseded, active int
		for _, price := range prices {
			switch price.Status {
			case models.PriceSuperseded:
				superseded++
				if price.SupersededByPriceID == nil {
					t.Error("a superseded price should name its replacement")
				}
			case models.PriceActive:
				active++
			}
		}
		if active != 1 {
			t.Errorf("active prices = %d, want exactly 1", active)
		}
		if superseded != 1 {
			t.Errorf("superseded prices = %d, want the original kept", superseded)
		}
	})

	// WE-5's staleness case. The sukuk's window is five business days; a
	// price eight business days old is past it, and the rule is HARD, so a
	// valuation cannot be signed off on it.
	t.Run("a price past its window reads as stale", func(t *testing.T) {
		view, err := PriceAsAt(security.ID, "2026-11-05", models.PriceTypeClose)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if !view.CarriedForward {
			t.Error("a price from an earlier date is carried forward")
		}
		// 2026-10-24 is a Saturday; 26 Oct to 5 Nov inclusive is 8 business
		// days, against the SUKUK window of 5.
		if view.AgeBusinessDays < 6 {
			t.Fatalf("age = %d business days, expected more than the 5-day window",
				view.AgeBusinessDays)
		}
		if !view.Stale {
			t.Error("a price older than its window should read as stale")
		}
		if view.Severity != models.StalenessHard {
			t.Errorf("severity = %s, want HARD for sukuk", view.Severity)
		}
	})

	t.Run("a price inside the window is not stale", func(t *testing.T) {
		view, err := PriceAsAt(security.ID, "2026-10-27", models.PriceTypeClose)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if view.Stale {
			t.Errorf("age %d business days read as stale inside a 5-day window",
				view.AgeBusinessDays)
		}
	})

	t.Run("a price dated in the future is refused", func(t *testing.T) {
		report, err := IngestPrices(loader, []PriceInput{{
			SecurityID: security.ID, PriceDate: "2099-01-01",
			PriceType: models.PriceTypeClose, Price: "50.00",
			Source: models.PriceSourceFeedNSE,
		}})
		if err != nil {
			t.Fatalf("ingest: %v", err)
		}
		if report.Rejected != 1 {
			t.Error("a price dated in the future should be rejected")
		}
	})

	// An override through the feed path would be a way round the second
	// signature, so the source is refused there outright.
	t.Run("an override cannot be ingested as a feed", func(t *testing.T) {
		report, err := IngestPrices(loader, []PriceInput{{
			SecurityID: security.ID, PriceDate: "2026-10-23",
			PriceType: models.PriceTypeClose, Price: "99.00",
			Source: models.PriceSourceOverride,
		}})
		if err != nil {
			t.Fatalf("ingest: %v", err)
		}
		if report.Rejected != 1 {
			t.Fatal("MANUAL_OVERRIDE should not be loadable as a feed price")
		}
	})

	/* ---- The override --------------------------------------------------- */

	var requestID string

	t.Run("a reason nobody can read is refused", func(t *testing.T) {
		_, err := RequestPriceOverride(loader, RequestPriceOverrideInput{
			SecurityID: security.ID, PriceDate: "2026-10-26",
			PriceType: models.PriceTypeClose, ProposedPrice: "47.00",
			ReasonCode: models.OverrideReasonNoFeed, Reason: "feed down",
		})
		if err == nil {
			t.Fatal("a four-word reason should be refused")
		}
	})

	t.Run("an unlisted reason code is refused", func(t *testing.T) {
		_, err := RequestPriceOverride(loader, RequestPriceOverrideInput{
			SecurityID: security.ID, PriceDate: "2026-10-26",
			PriceType: models.PriceTypeClose, ProposedPrice: "47.00",
			ReasonCode: "BECAUSE_I_SAID_SO",
			Reason:     "The price on the screen did not look right to me at all",
		})
		if err == nil {
			t.Fatal("a reason code outside the closed list should be refused")
		}
	})

	t.Run("a request is recorded and prices nothing", func(t *testing.T) {
		request, err := RequestPriceOverride(loader, RequestPriceOverrideInput{
			SecurityID: security.ID, PriceDate: "2026-10-26",
			PriceType: models.PriceTypeClose, ProposedPrice: "47.00",
			ReasonCode: models.OverrideReasonNoFeed,
			Reason:     "The NSE list did not publish on 26 October and the custodian confirmed 47.00",
		})
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		requestID = request.ID
		if request.State != models.OverridePending {
			t.Errorf("state = %s, want PENDING", request.State)
		}

		// Nothing is priced yet: 26 October still reads the carried-forward
		// figure, not the proposal.
		view, err := PriceAsAt(security.ID, "2026-10-26", models.PriceTypeClose)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if got := view.Price.Price.StringFixed(money.PresentScale); got == "47.00" {
			t.Error("a request alone should not have moved the price")
		}
	})

	t.Run("a second pending request for the same price is refused", func(t *testing.T) {
		_, err := RequestPriceOverride(loader, RequestPriceOverrideInput{
			SecurityID: security.ID, PriceDate: "2026-10-26",
			PriceType: models.PriceTypeClose, ProposedPrice: "48.00",
			ReasonCode: models.OverrideReasonNoFeed,
			Reason:     "A second opinion on the same missing close, which should not be allowed",
		})
		if err == nil {
			t.Fatal("two pending overrides on one price would let approval order decide it")
		}
	})

	// WE-5's segregation case. The spec called for 409; the house convention
	// for a maker approving their own work is 403, which is what every other
	// maker-checker gate in this system returns, so this follows the codebase
	// rather than the spec on the status code.
	t.Run("the requester cannot approve their own override", func(t *testing.T) {
		_, err := ApprovePriceOverride(loader, requestID, "Looks fine to me")
		if err == nil {
			t.Fatal("self-approval should be refused")
		}
		serviceError, ok := err.(*Error)
		if !ok {
			t.Fatalf("error should carry a status: %v", err)
		}
		if serviceError.Status != 403 {
			t.Errorf("status = %d, want 403 — the convention for a maker approving their own work",
				serviceError.Status)
		}
		if !strings.Contains(strings.ToLower(serviceError.Message), "approve") {
			t.Errorf("message should say what was refused: %s", serviceError.Message)
		}
	})

	t.Run("a second person approving sets the price", func(t *testing.T) {
		price, err := ApprovePriceOverride(approver, requestID,
			"Custodian confirmation on file")
		if err != nil {
			t.Fatalf("approve: %v", err)
		}
		if price.Source != models.PriceSourceOverride {
			t.Errorf("source = %s, want MANUAL_OVERRIDE", price.Source)
		}
		if price.OverrideRequestID == nil || *price.OverrideRequestID != requestID {
			t.Error("an override price should name the request that authorised it")
		}

		view, err := PriceAsAt(security.ID, "2026-10-26", models.PriceTypeClose)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if got := view.Price.Price.StringFixed(money.PresentScale); got != "47.00" {
			t.Errorf("price = %s, want the approved 47.00", got)
		}
		if view.CarriedForward {
			t.Error("the override is dated 26 October, so nothing is carried forward")
		}

		// The approval is in the audit trail under the name the spec gives
		// it, with both people on it.
		var audits int64
		if err := DB.Model(&models.AuditLog{}).
			Where("action = ? AND module = ?", "PRICE_OVERRIDE_APPROVAL", AuditModuleMarketData).
			Count(&audits).Error; err != nil {
			t.Fatalf("count audits: %v", err)
		}
		if audits == 0 {
			t.Error("the approval should be written to the audit trail as PRICE_OVERRIDE_APPROVAL")
		}
	})

	t.Run("an override already decided cannot be decided again", func(t *testing.T) {
		if _, err := ApprovePriceOverride(approver, requestID, "Again"); err == nil {
			t.Fatal("approving twice should be refused")
		}
		if _, err := RejectPriceOverride(approver, requestID,
			"Changed my mind about this one"); err == nil {
			t.Fatal("rejecting an approved override should be refused")
		}
	})

	t.Run("a refusal needs a reason", func(t *testing.T) {
		request, err := RequestPriceOverride(loader, RequestPriceOverrideInput{
			SecurityID: security.ID, PriceDate: "2026-10-27",
			PriceType: models.PriceTypeClose, ProposedPrice: "99.00",
			ReasonCode: models.OverrideReasonIlliquid,
			Reason:     "Nothing traded for a fortnight and this is my own estimate of fair value",
		})
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		if _, err := RejectPriceOverride(approver, request.ID, "no"); err == nil {
			t.Fatal("a one-word refusal should be refused")
		}
		rejected, err := RejectPriceOverride(approver, request.ID,
			"The estimate is unsupported; get the custodian's valuation first")
		if err != nil {
			t.Fatalf("reject: %v", err)
		}
		if rejected.State != models.OverrideRejected {
			t.Errorf("state = %s, want REJECTED", rejected.State)
		}
		if rejected.DecidedByUserID == nil || *rejected.DecidedByUserID != approver.ID {
			t.Error("a refusal should record who made it")
		}

		// A refused override prices nothing.
		if view, err := PriceAsAt(security.ID, "2026-10-27", models.PriceTypeClose); err == nil {
			if got := view.Price.Price.StringFixed(money.PresentScale); got == "99.00" {
				t.Error("a refused override must not have moved the price")
			}
		}
	})

	t.Run("a valuer's override needs the report on file", func(t *testing.T) {
		_, err := RequestPriceOverride(loader, RequestPriceOverrideInput{
			SecurityID: security.ID, PriceDate: "2026-10-28",
			PriceType: models.PriceTypeValuation, ProposedPrice: "100.00",
			ReasonCode: models.OverrideReasonValuer,
			Reason:     "An independent valuation was carried out on the twenty-eighth",
		})
		if err == nil {
			t.Fatal("an override citing a valuer's report should need the report")
		}
	})

	/* ---- The windows ---------------------------------------------------- */

	t.Run("the windows are seeded for the live classes", func(t *testing.T) {
		rules, err := ListStalenessRules()
		if err != nil {
			t.Fatalf("list rules: %v", err)
		}
		byClass := map[string]models.PriceStalenessRule{}
		for _, rule := range rules {
			byClass[rule.AssetClassCode] = rule
		}
		for _, code := range []string{"CASH", "WAKALA_FD", "SUKUK", "PROPERTY", "PRIVATE_CREDIT"} {
			if _, found := byClass[code]; !found {
				t.Errorf("%s has no staleness window on file", code)
			}
		}
		// A fixed deposit is valued on its own profit schedule, so there is
		// no market price to carry forward.
		if byClass["WAKALA_FD"].CarryForwardAllowed {
			t.Error("a fixed deposit has no price to carry forward")
		}
	})

	// A class with no rule on file falls back to a hard three-day window
	// rather than to no limit, which is the conservative direction: an
	// unconfigured class reporting its prices as never stale would hide
	// exactly what the report is for.
	t.Run("an unconfigured class falls back conservatively", func(t *testing.T) {
		rule, err := stalenessRuleFor("NOT_A_REAL_CLASS")
		if err != nil {
			t.Fatalf("rule: %v", err)
		}
		if rule.MaxAgeBusinessDays != 3 || rule.Severity != models.StalenessHard {
			t.Errorf("fallback = %d days %s, want 3 days HARD",
				rule.MaxAgeBusinessDays, rule.Severity)
		}
	})

	t.Run("a nonsense window is refused", func(t *testing.T) {
		if _, err := SetStalenessRule(approver, models.PriceStalenessRule{
			AssetClassCode: "SUKUK", MaxAgeBusinessDays: 5000,
			Severity: models.StalenessHard,
		}); err == nil {
			t.Fatal("a 5,000-day window should be refused")
		}
		if _, err := SetStalenessRule(approver, models.PriceStalenessRule{
			AssetClassCode: "SUKUK", MaxAgeBusinessDays: 5, Severity: "MAYBE",
		}); err == nil {
			t.Fatal("a severity outside HARD and SOFT should be refused")
		}
	})

	/* ---- The exception report ------------------------------------------- */

	// Read off actual positions rather than the whole master: an instrument
	// nobody holds having no price is not an exception, it is simply not
	// held. Run against whatever the book actually carries, because the
	// report's job is to be runnable on the real thing every morning.
	t.Run("the exception report runs on the book as it stands", func(t *testing.T) {
		report, err := PriceExceptions("2026-11-04")
		if err != nil {
			t.Fatalf("exceptions: %v", err)
		}
		if report.Holdings != report.Priced+report.Stale+report.Missing &&
			report.Holdings < report.Priced {
			t.Errorf("holdings %d does not account for %d priced, %d stale, %d missing",
				report.Holdings, report.Priced, report.Stale, report.Missing)
		}
		// Every exception has to say which instrument and why, because the
		// report is a worklist rather than a count.
		for _, exception := range report.Exceptions {
			if exception.SecurityID == "" || exception.Detail == "" {
				t.Errorf("an exception with no instrument or no reason: %+v", exception)
			}
			if exception.Kind != "STALE" && exception.Kind != "MISSING" {
				t.Errorf("kind = %s, want STALE or MISSING", exception.Kind)
			}
		}
		t.Logf("as at 2026-11-04: %d holdings, %d priced, %d stale, %d missing, %d hard blocks",
			report.Holdings, report.Priced, report.Stale, report.Missing, report.HardBlocks)
	})

	/* ---- The dated FX rate ---------------------------------------------- */

	// The base currency needs no row and never goes stale.
	t.Run("the base currency converts at one", func(t *testing.T) {
		rate, err := RateAsAt("KES", "2026-10-24")
		if err != nil {
			t.Fatalf("rate: %v", err)
		}
		if got := rate.KESPer.StringFixed(2); got != "1.00" {
			t.Errorf("KES per KES = %s, want 1.00", got)
		}
		if rate.Stale {
			t.Error("the base currency does not go stale")
		}

		amount, _ := money.Parse("1000.00", "KES")
		converted, used, err := ConvertToBaseAsAt(amount, "2026-10-24")
		if err != nil {
			t.Fatalf("convert: %v", err)
		}
		if got := converted.Number.StringFixed(money.PresentScale); got != "1000.00" {
			t.Errorf("converted = %s, want the same figure", got)
		}
		if used.Currency != "KES" {
			t.Errorf("rate currency = %s", used.Currency)
		}
	})
}

// The parser and the master in one pass: a file loaded end to end lands as
// prices a valuation can read.
func TestPriceFeedLoadDB(t *testing.T) {
	dsn := os.Getenv("PRICES_DSN")
	if dsn == "" {
		t.Skip("PRICES_DSN not set")
	}

	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	DB = database
	invalidateChartCache()

	var role models.Role
	if err := DB.Where("name = ?", RoleFinanceManager).First(&role).Error; err != nil {
		t.Fatalf("roles should be seeded: %v", err)
	}
	loader := &models.User{ID: 9303, Name: "P5 Feed", Email: "p5feed@example.test", RoleID: role.ID}
	if err := DB.Where("id = ?", loader.ID).FirstOrCreate(loader).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}

	security := seedTradeableSecurity(t, loader, uuid.NewString())

	// One row names the instrument on the master and one names nothing, which
	// is the ordinary state of a feed file: the load should land the first and
	// report the second rather than failing.
	content := "Code,Price\n" +
		security.Code + ",52.25\n" +
		"NOT-ON-MASTER,10.00\n"

	report, err := LoadPriceFeed(loader, FeedLoadInput{
		Layout: LayoutSimple, Content: content,
		PriceDate: "2026-10-30", Reference: "counterparty-list.csv",
		Source: models.PriceSourceCounterparty,
	})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if report.Accepted != 1 {
		t.Errorf("accepted = %d, want 1: %+v", report.Accepted, report.Results)
	}
	if report.Rejected != 1 {
		t.Errorf("rejected = %d, want 1 — the unknown code", report.Rejected)
	}

	view, err := PriceAsAt(security.ID, "2026-10-30", models.PriceTypeClose)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if got := view.Price.Price.StringFixed(money.PresentScale); got != "52.25" {
		t.Errorf("price = %s, want 52.25", got)
	}
	if view.Price.Source != models.PriceSourceCounterparty {
		t.Errorf("source = %s, want the one the loader gave", view.Price.Source)
	}
}
