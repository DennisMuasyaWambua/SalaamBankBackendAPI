package services

// Load tests against N1–N4 of docs/PHASE_3_4_SPEC.md §7.5 — the four
// numbers the day close has to meet for the operating window to actually
// close on time:
//
//	N1  posting p99 ≤ 250 ms at 50 concurrent writers
//	N2  full-book valuation (50 portfolios × 200 holdings) ≤ 120 s
//	N3  one portfolio's position: ≤ 150 ms derived, ≤ 20 ms materialised
//	N4  day-close preflight ≤ 30 s
//
// Each is a genuine measurement against a real database, not a benchmark
// tracked for trend: every one of them asserts its own target and fails the
// suite if it is missed, which is what makes R5's mitigation ("N2 target
// with a load test in CI") an actual gate rather than a sentence in a
// document.
//
// Thresholds are read from environment variables with the spec's own
// figures as defaults, so a slower CI runner can widen them without this
// file changing — the number that must never move without a conscious
// decision is the default, not what a one-off run happened to tolerate.
//
//	LOAD_DSN="host=localhost ... dbname=... sslmode=disable" \
//	    go test ./internal/services/ -run TestLoadN -v

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func loadThreshold(envVar string, fallback time.Duration) time.Duration {
	if raw := os.Getenv(envVar); raw != "" {
		if seconds, err := strconv.ParseFloat(raw, 64); err == nil {
			return time.Duration(seconds * float64(time.Second))
		}
	}
	return fallback
}

func connectForLoadTest(t *testing.T, dsn string) {
	t.Helper()
	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	DB = database
	invalidateChartCache()
}

/* ---- N1: posting latency under concurrency ----------------------------- */

// TestLoadN1PostingLatency posts from 50 goroutines at once, each against
// its own portfolio so the deferred balance trigger on one posting is never
// waiting on another's, and measures the p99 of a single posting's
// wall-clock time.
func TestLoadN1PostingLatency(t *testing.T) {
	dsn := os.Getenv("LOAD_DSN")
	if dsn == "" {
		t.Skip("LOAD_DSN not set")
	}
	connectForLoadTest(t, dsn)
	threshold := loadThreshold("LOAD_N1_P99_SECONDS", 250*time.Millisecond)

	var role models.Role
	if err := DB.Where("name = ?", RoleFinanceManager).First(&role).Error; err != nil {
		t.Fatalf("roles should be seeded: %v", err)
	}
	maker := &models.User{ID: 9801, Name: "N1 Maker", Email: "n1maker@example.test", RoleID: role.ID}
	checker := &models.User{ID: 9802, Name: "N1 Checker", Email: "n1checker@example.test", RoleID: role.ID}
	for _, user := range []*models.User{maker, checker} {
		if err := DB.Where("id = ?", user.ID).FirstOrCreate(user).Error; err != nil {
			t.Fatalf("seed user: %v", err)
		}
	}

	const writers = 50
	const postingsPerWriter = 4

	portfolios := make([]string, writers)
	for i := range portfolios {
		portfolio := models.Portfolio{
			ID: uuid.NewString(), Name: fmt.Sprintf("N1 Writer %03d", i),
			Currency: "KES", Status: "ACTIVE", PlacementAmount: 1,
		}
		if err := DB.Create(&portfolio).Error; err != nil {
			t.Fatalf("seed portfolio %d: %v", i, err)
		}
		portfolios[i] = portfolio.ID
	}

	latencies := make([]time.Duration, writers*postingsPerWriter)
	var wg sync.WaitGroup
	var firstErr error
	var mu sync.Mutex

	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(writer int) {
			defer wg.Done()
			for p := 0; p < postingsPerWriter; p++ {
				amount := money.NumericFromInt(int64(100 + p))
				lines := []ledgerLine{
					{
						AccountCode: AccClientCash, AccountRole: models.RoleCash,
						Side: models.SideDebit, ValueDate: "2026-04-01", Currency: "KES",
						Amount: amount, FXRate: money.NumericFromInt(1),
					},
					{
						AccountCode: AccClientContributions, AccountRole: models.RoleClientCapital,
						Side: models.SideCredit, ValueDate: "2026-04-01", Currency: "KES",
						Amount: amount, FXRate: money.NumericFromInt(1),
					},
				}
				started := time.Now()
				err := withLedgerTransaction(func(tx *gorm.DB) error {
					_, err := postLedgerTransaction(tx, maker, checker, PostLedgerInput{
						TransactionType: models.LedgerCashDeposit, PortfolioID: portfolios[writer],
						BaseCurrency: "KES", TradeDate: "2026-04-01", SettlementDate: "2026-04-01",
						Narration: "N1 load test", Lines: lines,
					})
					return err
				})
				elapsed := time.Since(started)

				mu.Lock()
				latencies[writer*postingsPerWriter+p] = elapsed
				if err != nil && firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
			}
		}(w)
	}
	wg.Wait()

	if firstErr != nil {
		t.Fatalf("a posting failed under concurrency: %v", firstErr)
	}

	p99 := percentile(latencies, 99)
	t.Logf("N1: %d postings from %d concurrent writers, p99 = %s (threshold %s)",
		len(latencies), writers, p99, threshold)
	if p99 > threshold {
		t.Errorf("N1: p99 posting latency = %s, want <= %s", p99, threshold)
	}
}

/* ---- N2: full-book valuation throughput --------------------------------- */

// TestLoadN2FullBookValuation seeds 50 portfolios holding the same 200
// securities each — a shared universe, which is the realistic shape of a
// firm's book, rather than 10,000 one-off instruments nobody else holds —
// and times valuing every one of them.
//
// The holdings are inserted directly rather than through postLedgerTransaction:
// what this test measures is RunPortfolioValuation's throughput over a large
// book, which N1 above already covers on the posting side, and seeding
// 20,000 lines through the full service path would measure the seeding, not
// the valuation.
func TestLoadN2FullBookValuation(t *testing.T) {
	dsn := os.Getenv("LOAD_DSN")
	if dsn == "" {
		t.Skip("LOAD_DSN not set")
	}
	connectForLoadTest(t, dsn)
	threshold := loadThreshold("LOAD_N2_SECONDS", 120*time.Second)

	var role models.Role
	if err := DB.Where("name = ?", RoleFinanceManager).First(&role).Error; err != nil {
		t.Fatalf("roles should be seeded: %v", err)
	}
	maker := &models.User{ID: 9803, Name: "N2 Maker", Email: "n2maker@example.test", RoleID: role.ID}
	checker := &models.User{ID: 9804, Name: "N2 Checker", Email: "n2checker@example.test", RoleID: role.ID}
	for _, user := range []*models.User{maker, checker} {
		if err := DB.Where("id = ?", user.ID).FirstOrCreate(user).Error; err != nil {
			t.Fatalf("seed user: %v", err)
		}
	}

	const portfolioCount = 50
	const holdingsPerPortfolio = 200
	const asOf = "2026-04-15"

	securities := seedLoadTestUniverse(t, maker, holdingsPerPortfolio, asOf)

	portfolioIDs := make([]string, portfolioCount)
	seedStarted := time.Now()
	for p := 0; p < portfolioCount; p++ {
		portfolio := models.Portfolio{
			ID: uuid.NewString(), Name: fmt.Sprintf("N2 Book %03d", p),
			Currency: "KES", Status: "ACTIVE", PlacementAmount: 1,
		}
		if err := DB.Create(&portfolio).Error; err != nil {
			t.Fatalf("seed portfolio %d: %v", p, err)
		}
		portfolioIDs[p] = portfolio.ID
		seedLoadTestHoldings(t, maker, checker, portfolio.ID, securities, asOf)
	}
	t.Logf("N2: seeded %d portfolios x %d holdings in %s",
		portfolioCount, holdingsPerPortfolio, time.Since(seedStarted))

	started := time.Now()
	report, err := RunPortfolioValuation(maker, checker, ValuationRunInput{
		AsOf: asOf, PortfolioIDs: portfolioIDs,
	})
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("valuation run: %v", err)
	}
	if report.Failed > 0 {
		for _, result := range report.Results {
			if result.Problem != "" {
				t.Logf("  %s: %s", result.PortfolioID, result.Problem)
			}
		}
		t.Fatalf("N2: %d of %d portfolios failed to value", report.Failed, report.Portfolios)
	}

	t.Logf("N2: valued %d portfolios (%d holdings each) in %s (threshold %s)",
		report.Valued, holdingsPerPortfolio, elapsed, threshold)
	if elapsed > threshold {
		t.Errorf("N2: full-book valuation took %s, want <= %s", elapsed, threshold)
	}
}

/* ---- N3: position query latency, derived vs materialised ---------------- */

// TestLoadN3PositionQueryLatency times the same portfolio's position two
// ways: DerivePositions, which replays every posted line, and a direct read
// of positions_materialized, which is the cache RebuildPositions keeps for
// exactly this reason. The materialised read exists because the derived one
// is too slow to run on every page load as the book grows — this is the
// test that keeps that justification honest.
func TestLoadN3PositionQueryLatency(t *testing.T) {
	dsn := os.Getenv("LOAD_DSN")
	if dsn == "" {
		t.Skip("LOAD_DSN not set")
	}
	connectForLoadTest(t, dsn)
	derivedThreshold := loadThreshold("LOAD_N3_DERIVED_SECONDS", 150*time.Millisecond)
	materialisedThreshold := loadThreshold("LOAD_N3_MATERIALISED_SECONDS", 20*time.Millisecond)

	var role models.Role
	if err := DB.Where("name = ?", RoleFinanceManager).First(&role).Error; err != nil {
		t.Fatalf("roles should be seeded: %v", err)
	}
	maker := &models.User{ID: 9805, Name: "N3 Maker", Email: "n3maker@example.test", RoleID: role.ID}
	checker := &models.User{ID: 9808, Name: "N3 Checker", Email: "n3checker@example.test", RoleID: role.ID}
	for _, user := range []*models.User{maker, checker} {
		if err := DB.Where("id = ?", user.ID).FirstOrCreate(user).Error; err != nil {
			t.Fatalf("seed user: %v", err)
		}
	}

	const holdings = 200
	const asOf = "2026-04-20"

	securities := seedLoadTestUniverse(t, maker, holdings, asOf)
	portfolio := models.Portfolio{
		ID: uuid.NewString(), Name: "N3 Position Query", Currency: "KES",
		Status: "ACTIVE", PlacementAmount: 1,
	}
	if err := DB.Create(&portfolio).Error; err != nil {
		t.Fatalf("seed portfolio: %v", err)
	}
	seedLoadTestHoldings(t, maker, checker, portfolio.ID, securities, asOf)

	// Warm the cache the materialised read depends on.
	if _, err := RebuildPositions(asOf, BasisTradeDate); err != nil {
		t.Fatalf("rebuild positions: %v", err)
	}

	started := time.Now()
	derived, err := DerivePositions(portfolio.ID, asOf, BasisTradeDate)
	derivedElapsed := time.Since(started)
	if err != nil {
		t.Fatalf("derive positions: %v", err)
	}
	if len(derived) != holdings {
		t.Fatalf("derived %d positions, want %d", len(derived), holdings)
	}
	t.Logf("N3: derived %d positions in %s (threshold %s)", len(derived), derivedElapsed, derivedThreshold)
	if derivedElapsed > derivedThreshold {
		t.Errorf("N3: derived position query took %s, want <= %s", derivedElapsed, derivedThreshold)
	}

	started = time.Now()
	var cached []models.PositionSnapshot
	err = DB.Where("portfolio_id = ? AND as_of = ? AND basis = ?", portfolio.ID, asOf, BasisTradeDate).
		Find(&cached).Error
	materialisedElapsed := time.Since(started)
	if err != nil {
		t.Fatalf("read materialised positions: %v", err)
	}
	if len(cached) != holdings {
		t.Fatalf("materialised read found %d positions, want %d", len(cached), holdings)
	}
	t.Logf("N3: read %d materialised positions in %s (threshold %s)",
		len(cached), materialisedElapsed, materialisedThreshold)
	if materialisedElapsed > materialisedThreshold {
		t.Errorf("N3: materialised position query took %s, want <= %s",
			materialisedElapsed, materialisedThreshold)
	}
}

/* ---- N4: day-close preflight latency ------------------------------------ */

// TestLoadN4DayClosePreflightLatency times a full preflight — every gate,
// against a book with real activity on the date — rather than an empty one,
// which every gate would pass trivially and quickly regardless of whether
// the queries behind it scale.
func TestLoadN4DayClosePreflightLatency(t *testing.T) {
	dsn := os.Getenv("LOAD_DSN")
	if dsn == "" {
		t.Skip("LOAD_DSN not set")
	}
	connectForLoadTest(t, dsn)
	threshold := loadThreshold("LOAD_N4_SECONDS", 30*time.Second)

	var role models.Role
	if err := DB.Where("name = ?", RoleFinanceManager).First(&role).Error; err != nil {
		t.Fatalf("roles should be seeded: %v", err)
	}
	maker := &models.User{ID: 9806, Name: "N4 Maker", Email: "n4maker@example.test", RoleID: role.ID}
	checker := &models.User{ID: 9807, Name: "N4 Checker", Email: "n4checker@example.test", RoleID: role.ID}
	for _, user := range []*models.User{maker, checker} {
		if err := DB.Where("id = ?", user.ID).FirstOrCreate(user).Error; err != nil {
			t.Fatalf("seed user: %v", err)
		}
	}

	const portfolioCount = 20
	const holdingsPerPortfolio = 50
	const asOf = "2026-04-25"

	securities := seedLoadTestUniverse(t, maker, holdingsPerPortfolio, asOf)
	portfolioIDs := make([]string, portfolioCount)
	for p := 0; p < portfolioCount; p++ {
		portfolio := models.Portfolio{
			ID: uuid.NewString(), Name: fmt.Sprintf("N4 Book %03d", p),
			Currency: "KES", Status: "ACTIVE", PlacementAmount: 1,
		}
		if err := DB.Create(&portfolio).Error; err != nil {
			t.Fatalf("seed portfolio %d: %v", p, err)
		}
		portfolioIDs[p] = portfolio.ID
		seedLoadTestHoldings(t, maker, checker, portfolio.ID, securities, asOf)
	}

	if _, err := RunPortfolioValuation(maker, checker, ValuationRunInput{
		AsOf: asOf, PortfolioIDs: portfolioIDs,
	}); err != nil {
		t.Fatalf("valuation run: %v", err)
	}

	started := time.Now()
	preflight, err := PreflightDay(maker, asOf)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("preflight: %v", err)
	}

	t.Logf("N4: preflight across %d portfolios in %s (threshold %s), can_lock=%v",
		portfolioCount, elapsed, threshold, preflight.CanLock)
	if elapsed > threshold {
		t.Errorf("N4: day-close preflight took %s, want <= %s", elapsed, threshold)
	}
}

/* ---- shared fixtures ----------------------------------------------------- */

// seedLoadTestUniverse is a shared pool of securities every load-test
// portfolio draws from — a firm's actual book holds the same universe
// across many portfolios, not a one-off instrument per holding, and sharing
// the pool is what keeps seeding fast enough to run in CI.
func seedLoadTestUniverse(t *testing.T, actor *models.User, count int, asOf string) []models.Security {
	t.Helper()

	var assetClass models.AssetClass
	if err := DB.Where("code = ?", "SUKUK").First(&assetClass).Error; err != nil {
		t.Fatalf("the SUKUK asset class should be seeded: %v", err)
	}
	issuer := models.Issuer{
		ID: uuid.NewString(), Name: "Load Test Issuer " + uuid.NewString()[:8],
		CountryCode: "KE", Active: true,
	}
	if err := DB.Create(&issuer).Error; err != nil {
		t.Fatalf("seed issuer: %v", err)
	}

	securities := make([]models.Security, count)
	prices := make([]models.Price, count)
	for i := 0; i < count; i++ {
		securities[i] = models.Security{
			ID: uuid.NewString(), Code: fmt.Sprintf("LOAD-%04d-%s", i, uuid.NewString()[:6]),
			Name: fmt.Sprintf("Load Test Security %04d", i),
			IssuerID: issuer.ID, AssetClassID: assetClass.ID, AssetClassCode: assetClass.Code,
			InstrumentType: models.InstrumentSukuk, MarketCode: models.MarketCBK,
			Currency: "KES", PriceQuotation: models.QuotationUnit,
			UniverseStatus: models.UniverseApproved, ShariahStatus: models.ShariahApproved,
			CreatedByUserID: actor.ID,
		}
		prices[i] = models.Price{
			ID: uuid.NewString(), SecurityID: securities[i].ID, PriceDate: asOf,
			PriceType: models.PriceTypeClose, Price: money.NumericFromInt(100),
			Currency: "KES", Source: models.PriceSourceFeedNSE, Status: models.PriceActive,
			IngestedAt: time.Now(),
		}
	}
	if err := DB.CreateInBatches(securities, 200).Error; err != nil {
		t.Fatalf("seed securities: %v", err)
	}
	if err := DB.CreateInBatches(prices, 200).Error; err != nil {
		t.Fatalf("seed prices: %v", err)
	}
	return securities
}

// seedLoadTestHoldings posts one balanced ledger transaction giving a
// portfolio every security in the universe, inserted directly for seeding
// speed — see the TestLoadN2FullBookValuation comment on why this bypasses
// postLedgerTransaction. The deferred balance trigger still fires at commit,
// so a mistake here fails loudly rather than producing a book that quietly
// does not balance.
func seedLoadTestHoldings(t *testing.T, maker, checker *models.User, portfolioID string,
	securities []models.Security, asOf string) {
	t.Helper()

	header := models.LedgerTransaction{
		ID: uuid.NewString(), Reference: "LOAD" + uuid.NewString()[:16],
		TransactionType: models.LedgerOpeningBalance, PortfolioID: portfolioID,
		BaseCurrency: "KES", TradeDate: asOf, SettlementDate: asOf,
		Narration: "Load test holdings", Status: models.LedgerPosted,
		SourceSystem:     "LOAD_TEST",
		EnteredByUserID:  maker.ID, EnteredByName: maker.Name,
		ApprovedByUserID: checker.ID, ApprovedByName: checker.Name,
	}

	lines := make([]models.TransactionLine, 0, len(securities)*2)
	lineNo := 1
	for _, security := range securities {
		securityID := security.ID
		lines = append(lines,
			models.TransactionLine{
				ID: uuid.NewString(), TransactionID: header.ID, LineNo: lineNo,
				AccountCode: AccClientInvestments, AccountRole: models.RoleHolding,
				PortfolioID: portfolioID, SecurityID: &securityID,
				Side: models.SideDebit, ValueDate: asOf, Currency: "KES",
				Amount: money.NumericFromInt(100), FXRate: money.NumericFromInt(1),
				BaseAmount: money.NumericFromInt(100), Quantity: money.NumericFromInt(1),
			},
			models.TransactionLine{
				ID: uuid.NewString(), TransactionID: header.ID, LineNo: lineNo + 1,
				AccountCode: AccClientContributions, AccountRole: models.RoleClientCapital,
				PortfolioID: portfolioID,
				Side: models.SideCredit, ValueDate: asOf, Currency: "KES",
				Amount: money.NumericFromInt(100), FXRate: money.NumericFromInt(1),
				BaseAmount: money.NumericFromInt(100), Quantity: money.Numeric{},
			},
		)
		lineNo += 2
	}

	err := withLedgerTransaction(func(tx *gorm.DB) error {
		if err := tx.Create(&header).Error; err != nil {
			return err
		}
		return tx.CreateInBatches(lines, 500).Error
	})
	if err != nil {
		t.Fatalf("seed holdings for %s: %v", portfolioID, err)
	}
}

/* ---- statistics ----------------------------------------------------------- */

// percentile is the simplest honest implementation: sort, index. Fine for a
// load test's own sample sizes, which never run large enough to need
// anything cleverer.
func percentile(samples []time.Duration, p int) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	sorted := make([]time.Duration, len(samples))
	copy(sorted, samples)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	index := (p * len(sorted)) / 100
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return sorted[index]
}
