package services

import (
	"testing"
	"time"
)

// bucketProfitTrend is pure, so the window arithmetic and the month folding
// are pinned here without a database. The query that feeds it is trusted to
// filter by type, status and reversal; what matters here is that the twelve
// months come out in order, that empty months are present at zero and that a
// row outside the window cannot leak in.

func TestBucketProfitTrendCoversTwelveMonthsEndingNow(t *testing.T) {
	now := time.Date(2026, time.September, 17, 10, 0, 0, 0, time.UTC)
	trend := bucketProfitTrend(now, nil)

	if trend.From != "2025-10" || trend.To != "2026-09" {
		t.Fatalf("window = %s..%s, want 2025-10..2026-09", trend.From, trend.To)
	}
	if len(trend.Points) != profitTrendMonths {
		t.Fatalf("points = %d, want %d", len(trend.Points), profitTrendMonths)
	}
	if trend.Points[0].Period != "2025-10" || trend.Points[11].Period != "2026-09" {
		t.Fatalf("points run %s..%s", trend.Points[0].Period, trend.Points[11].Period)
	}
	for _, point := range trend.Points {
		if point.Amount != 0 {
			t.Fatalf("%s = %v with no rows, want 0", point.Period, point.Amount)
		}
	}
	if trend.Total != 0 {
		t.Fatalf("total = %v, want 0", trend.Total)
	}
	if trend.Basis == "" {
		t.Fatal("basis must state what the series is made of")
	}
}

func TestBucketProfitTrendSumsByMonthAndIgnoresStrays(t *testing.T) {
	now := time.Date(2026, time.September, 17, 10, 0, 0, 0, time.UTC)
	rows := []profitRow{
		{TxnDate: "2026-09-01", BaseAmount: 100},
		{TxnDate: "2026-09-15T00:00:00Z", BaseAmount: 50.005}, // driver timestamp form
		{TxnDate: "2026-03-02", BaseAmount: 20},
		{TxnDate: "2025-10-31", BaseAmount: 5},   // first day of the window's first month counts
		{TxnDate: "2025-09-30", BaseAmount: 999}, // the month before the window
		{TxnDate: "", BaseAmount: 999},           // undated: dropped, not crashed on
	}
	trend := bucketProfitTrend(now, rows)

	byPeriod := map[string]float64{}
	for _, point := range trend.Points {
		byPeriod[point.Period] = point.Amount
	}
	if got := byPeriod["2026-09"]; got != 150.01 {
		t.Fatalf("2026-09 = %v, want 150.01", got)
	}
	if got := byPeriod["2026-03"]; got != 20 {
		t.Fatalf("2026-03 = %v, want 20", got)
	}
	if got := byPeriod["2025-10"]; got != 5 {
		t.Fatalf("2025-10 = %v, want 5", got)
	}
	if _, present := byPeriod["2025-09"]; present {
		t.Fatal("a month before the window must not appear")
	}
	if trend.Total != 175.01 {
		t.Fatalf("total = %v, want 175.01", trend.Total)
	}
}

func TestBucketProfitTrendCrossesAYearBoundary(t *testing.T) {
	now := time.Date(2026, time.January, 3, 0, 0, 0, 0, time.UTC)
	trend := bucketProfitTrend(now, nil)
	if trend.From != "2025-02" || trend.To != "2026-01" {
		t.Fatalf("window = %s..%s, want 2025-02..2026-01", trend.From, trend.To)
	}
}

func TestShareOf(t *testing.T) {
	cases := []struct {
		part, whole, want float64
	}{
		{25, 100, 25},
		{1, 3, 33.33},
		{0, 100, 0},
		{50, 0, 0}, // nothing to be a share of
		{50, -10, 0},
	}
	for _, c := range cases {
		if got := shareOf(c.part, c.whole); got != c.want {
			t.Errorf("shareOf(%v, %v) = %v, want %v", c.part, c.whole, got, c.want)
		}
	}
}
