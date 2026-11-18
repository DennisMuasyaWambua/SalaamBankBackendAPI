package services

// Benchmarks and their levels.
//
// Built in Sprint 5 rather than with the performance reporting it serves,
// because a benchmark is only worth anything as a series. Comparing a
// portfolio's return to an index over the last year needs the index level on
// every date in that year, and a series started the day the reporting is
// built starts empty — there is no way to backfill a level nobody captured.
// So the capture goes in now and the comparison comes later.
//
// Funds already carry a free-text `benchmark` field, which is a label rather
// than a series. That stays as it is; this table is what a level is read
// from, keyed by code, and a fund can be pointed at one when the performance
// work lands.

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// BenchmarkInput describes an index to track.
type BenchmarkInput struct {
	Code     string `json:"code"`
	Name     string `json:"name"`
	Currency string `json:"currency"`
	Notes    string `json:"notes"`
}

// CreateBenchmark registers an index.
func CreateBenchmark(actor *models.User, input BenchmarkInput) (*models.Benchmark, error) {
	code := strings.ToUpper(strings.TrimSpace(input.Code))
	if code == "" {
		return nil, BadRequest("Give the benchmark a short code")
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, BadRequest("Give the benchmark a name")
	}
	currency := strings.ToUpper(strings.TrimSpace(input.Currency))
	if currency == "" {
		currency = "KES"
	}

	var existing models.Benchmark
	err := DB.Where("upper(code) = ?", code).First(&existing).Error
	if err == nil {
		return nil, Conflict("A benchmark coded " + code + " is already on file")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	benchmark := models.Benchmark{
		ID: uuid.NewString(), Code: code, Name: name,
		Currency: currency, Notes: strings.TrimSpace(input.Notes), Active: true,
	}
	if err := DB.Create(&benchmark).Error; err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModuleMarketData, "Registered a benchmark",
		code, name+" in "+currency)
	return &benchmark, nil
}

// ListBenchmarks returns the indices, active first.
func ListBenchmarks(includeInactive bool) ([]models.Benchmark, error) {
	query := DB.Order("active DESC, code")
	if !includeInactive {
		query = query.Where("active = ?", true)
	}
	var benchmarks []models.Benchmark
	err := query.Find(&benchmarks).Error
	return benchmarks, err
}

// DeactivateBenchmark retires an index without deleting it, because the
// levels already captured still explain a comparison made last year.
func DeactivateBenchmark(actor *models.User, benchmarkID string) error {
	benchmark, err := loadBenchmark(benchmarkID)
	if err != nil {
		return err
	}
	if err := DB.Model(&models.Benchmark{}).Where("id = ?", benchmark.ID).
		Updates(map[string]any{"active": false, "updated_at": time.Now()}).Error; err != nil {
		return err
	}
	RecordAudit(actor, AuditModuleMarketData, "Retired a benchmark",
		benchmark.Code, "The levels already captured are kept")
	return nil
}

/* ---- Levels ------------------------------------------------------------ */

// BenchmarkLevelInput is one index level.
type BenchmarkLevelInput struct {
	LevelDate string `json:"level_date"`
	Level     string `json:"level"`
	Source    string `json:"source"`
}

// IngestBenchmarkLevels records levels, newest figure winning for a date.
//
// Unlike a price, a level is overwritten rather than superseded. A benchmark
// is a published external number carrying no entitlement — nothing is bought,
// sold or valued on it, so there is no figure anybody needs proving was used
// at the time. Keeping a supersede chain here would be ceremony.
func IngestBenchmarkLevels(actor *models.User, benchmarkID string, inputs []BenchmarkLevelInput) (int, error) {
	benchmark, err := loadBenchmark(benchmarkID)
	if err != nil {
		return 0, err
	}

	written := 0
	for _, input := range inputs {
		levelDate, err := requireDate(input.LevelDate, "level_date")
		if err != nil {
			return written, err
		}
		if levelDate > time.Now().Format(dateLayout) {
			return written, BadRequest("A benchmark level cannot be dated in the future")
		}
		figure, err := money.NumericFromString(input.Level)
		if err != nil {
			return written, BadRequest("level must be a decimal number")
		}
		if figure.IsNegative() {
			return written, BadRequest("A benchmark level cannot be negative")
		}
		source := strings.ToUpper(strings.TrimSpace(input.Source))
		if source == "" {
			source = models.PriceSourceFeedNSE
		}

		level := models.BenchmarkLevel{
			BenchmarkID: benchmark.ID, LevelDate: levelDate,
			Level: figure, Source: source, IngestedAt: time.Now(),
		}
		err = DB.Where("benchmark_id = ? AND level_date = ?", benchmark.ID, levelDate).
			Assign(map[string]any{
				"level": figure, "source": source, "ingested_at": level.IngestedAt,
			}).FirstOrCreate(&level).Error
		if err != nil {
			return written, err
		}
		written++
	}

	if written > 0 {
		RecordAudit(actor, AuditModuleMarketData, "Ingested benchmark levels",
			benchmark.Code, fmt.Sprintf("%d levels", written))
	}
	return written, nil
}

// ListBenchmarkLevels returns a window of the series, oldest first, which is
// the order a return is computed in.
func ListBenchmarkLevels(benchmarkID, from, to string) ([]models.BenchmarkLevel, error) {
	benchmark, err := loadBenchmark(benchmarkID)
	if err != nil {
		return nil, err
	}
	query := DB.Where("benchmark_id = ?", benchmark.ID)
	if from = strings.TrimSpace(from); from != "" {
		query = query.Where("level_date >= ?", normaliseDate(from))
	}
	if to = strings.TrimSpace(to); to != "" {
		query = query.Where("level_date <= ?", normaliseDate(to))
	}
	var levels []models.BenchmarkLevel
	err = query.Order("level_date ASC").Limit(2000).Find(&levels).Error
	return levels, err
}

// BenchmarkLevelAsAt is the level on a date, or the last one before it.
//
// Carried forward without complaint: an index not published on a public
// holiday is not a data problem, and nothing is valued on this figure.
func BenchmarkLevelAsAt(benchmarkID, asOf string) (*models.BenchmarkLevel, error) {
	var level models.BenchmarkLevel
	err := DB.Where("benchmark_id = ? AND level_date <= ?", benchmarkID, normaliseDate(asOf)).
		Order("level_date DESC").First(&level).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("No level is on file for that benchmark on or before " + asOf)
		}
		return nil, err
	}
	return &level, nil
}

func loadBenchmark(benchmarkID string) (*models.Benchmark, error) {
	benchmarkID = strings.TrimSpace(benchmarkID)
	var benchmark models.Benchmark
	err := DB.Where("id = ? OR upper(code) = ?", benchmarkID, strings.ToUpper(benchmarkID)).
		First(&benchmark).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Benchmark not found")
		}
		return nil, err
	}
	return &benchmark, nil
}
