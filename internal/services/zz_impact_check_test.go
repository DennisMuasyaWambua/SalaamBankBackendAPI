package services

import (
	"os"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Read-only: prints every fixed deposit's schedule shape as it now computes,
// so the merge's blast radius across the real book can be read off. Creates
// and changes nothing.
func TestCheckScheduleImpact(t *testing.T) {
	dsn := os.Getenv("CHECK_DSN")
	if dsn == "" {
		t.Skip("CHECK_DSN not set")
	}
	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	DB = database

	type row struct {
		ID          string
		OrderNumber string
	}
	var orders []row
	if err := DB.Table("orders").
		Select("id, order_number").
		Where("asset_class ILIKE ? AND status IN ?", "%fixed deposit%", []string{"APPROVED", "ROLLED_OVER"}).
		Order("placement_date").Scan(&orders).Error; err != nil {
		t.Fatalf("list: %v", err)
	}

	for _, order := range orders {
		schedule, err := FixedDepositProfitScheduleFor(order.ID, "")
		if err != nil {
			t.Errorf("%s: %v", order.OrderNumber, err)
			continue
		}
		days := 0
		for _, month := range schedule.Months {
			days += month.Days
		}
		dupes := map[string]int{}
		for _, month := range schedule.Months {
			dupes[month.Period]++
		}
		repeated := ""
		for period, n := range dupes {
			if n > 1 {
				repeated += " REPEATED:" + period
			}
		}
		t.Logf("%-10s %s -> %s  rows=%-3d days=%-5d gross=%11.2f%s",
			order.OrderNumber, schedule.PlacementDate, schedule.MaturityDate,
			len(schedule.Months), days, schedule.Total.GrossProfit, repeated)
	}
}
