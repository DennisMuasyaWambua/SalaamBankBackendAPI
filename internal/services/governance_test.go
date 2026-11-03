package services

// What reg 16 and reg 12 actually turn on is a clock, so that is what is
// tested here: when a complainant becomes owed an update, when a complaint
// becomes reportable to the CMA, and when a conflict entry falls due review.
// All of it is pure over (record, now) and the limits register, so none of it
// needs a database.

import (
	"testing"
	"time"

	"fundmanagementbackend/internal/models"
)

// A fixed "now", so a test never depends on the day it is run.
var governanceNow = time.Date(2026, 11, 2, 9, 30, 0, 0, time.UTC)

// The clocks read their thresholds through the limits register, which goes to
// the database on a cold cache. Priming it from the statement's own defaults
// keeps these tests to the arithmetic they are about — see risk_test.go's
// withLimits, which this shares.
func governanceClock(t *testing.T) {
	t.Helper()
	withLimits(t, nil)
}

func daysBefore(days int) string {
	return governanceNow.AddDate(0, 0, -days).Format(dateLayout)
}

func daysAfter(days int) string {
	return governanceNow.AddDate(0, 0, days).Format(dateLayout)
}

func TestComplaintAgeCountsFromReceipt(t *testing.T) {
	governanceClock(t)

	due := daysAfter(5)
	view := describeComplaint(models.Complaint{
		ReceivedOn:    daysBefore(95),
		Status:        models.ComplaintInvestigating,
		NextUpdateDue: &due,
	}, governanceNow)

	if view.DaysOpen != 95 {
		t.Errorf("days open = %d, want 95", view.DaysOpen)
	}
	if !view.Open {
		t.Error("a complaint under investigation should read as open")
	}
	// Past three months unresolved: reg 16 makes it reportable.
	if !view.EscalationDue {
		t.Error("a complaint open 95 days unresolved should be reportable to the CMA")
	}
	if view.UpdateOverdue {
		t.Error("an update due in 5 days is not overdue")
	}
}

func TestComplaintUpdateOverdueOncePastDue(t *testing.T) {
	governanceClock(t)

	due := daysBefore(3)
	view := describeComplaint(models.Complaint{
		ReceivedOn:    daysBefore(100),
		Status:        models.ComplaintOpen,
		NextUpdateDue: &due,
	}, governanceNow)

	if !view.UpdateOverdue {
		t.Error("an update due 3 days ago should be overdue")
	}
	if view.DaysToNextUpdate != -3 {
		t.Errorf("days to next update = %d, want -3", view.DaysToNextUpdate)
	}
}

// Resolving stops both clocks: the complainant is no longer waiting, and the
// regulator's three-month window is about unresolved complaints.
func TestResolvedComplaintIsNeitherChasedNorReportable(t *testing.T) {
	governanceClock(t)

	resolved := daysBefore(10)
	due := daysBefore(40)
	view := describeComplaint(models.Complaint{
		ReceivedOn:    daysBefore(120),
		Status:        models.ComplaintResolved,
		ResolvedOn:    &resolved,
		NextUpdateDue: &due,
	}, governanceNow)

	if view.EscalationDue {
		t.Error("a resolved complaint is not reportable as unresolved")
	}
	if view.UpdateOverdue {
		t.Error("a resolved complaint is not owed a progress update")
	}
	// Age is measured to resolution, not to today — "how long did this take"
	// is the question the register is asked at an inspection.
	if view.DaysOpen != 110 {
		t.Errorf("days open = %d, want 110 (receipt to resolution)", view.DaysOpen)
	}
}

func TestEscalatedComplaintIsNotReportedTwice(t *testing.T) {
	governanceClock(t)

	escalated := governanceNow.AddDate(0, 0, -2)
	view := describeComplaint(models.Complaint{
		ReceivedOn:  daysBefore(150),
		Status:      models.ComplaintInvestigating,
		EscalatedAt: &escalated,
	}, governanceNow)

	if view.EscalationDue {
		t.Error("a complaint already reported to the CMA should not be chased again")
	}
}

// A closed or withdrawn file is finished, whatever its age.
func TestClosedComplaintIsNotReportable(t *testing.T) {
	governanceClock(t)

	for _, status := range []string{models.ComplaintClosed, models.ComplaintWithdrawn} {
		view := describeComplaint(models.Complaint{
			ReceivedOn: daysBefore(400),
			Status:     status,
		}, governanceNow)

		if view.EscalationDue {
			t.Errorf("a %s complaint should not be reportable", status)
		}
		if view.Open {
			t.Errorf("a %s complaint should not read as open", status)
		}
	}
}

// The thresholds are data: the Board moving the escalation window moves when
// a complaint becomes reportable, with no release.
func TestComplaintEscalationFollowsTheLimitsRegister(t *testing.T) {
	governanceClock(t)

	complaint := models.Complaint{
		ReceivedOn: daysBefore(40),
		Status:     models.ComplaintInvestigating,
	}

	if describeComplaint(complaint, governanceNow).EscalationDue {
		t.Fatal("40 days is inside the 90-day default, so nothing is reportable yet")
	}

	withLimits(t, map[string]float64{LimitComplaintEscalationDays: 30})
	if !describeComplaint(complaint, governanceNow).EscalationDue {
		t.Error("with the window at 30 days, a 40-day complaint should be reportable")
	}
}

func TestEscalationCountdownReadsFromTheStampedDeadline(t *testing.T) {
	governanceClock(t)

	deadline := governanceNow.Add(9 * time.Hour)
	view := describeComplaint(models.Complaint{
		ReceivedOn:      daysBefore(95),
		Status:          models.ComplaintInvestigating,
		EscalationDueAt: &deadline,
	}, governanceNow)

	if !view.EscalationDue {
		t.Fatal("a 95-day unresolved complaint should be reportable")
	}
	if view.HoursToEscalate != 9 {
		t.Errorf("hours to escalate = %d, want 9", view.HoursToEscalate)
	}
}

/* ---- Conflicts of interest -------------------------------------------- */

// Reg 12 asks for a measure and a disclosure as separate things. A measure
// typed in without the date it took effect has not been applied, and the
// register must not report it as mitigated.
func TestConflictIsMitigatedOnlyWithBothMeasureAndDate(t *testing.T) {
	governanceClock(t)

	measureOnly := describeConflict(models.ConflictOfInterest{
		IdentifiedOn:      daysBefore(10),
		Status:            models.ConflictIdentified,
		MitigationMeasure: "Recused from every decision on this counterparty",
	}, governanceNow)
	if measureOnly.Mitigated {
		t.Error("a measure with no effective date should not read as mitigated")
	}

	applied := daysBefore(9)
	both := describeConflict(models.ConflictOfInterest{
		IdentifiedOn:      daysBefore(10),
		Status:            models.ConflictMitigated,
		MitigationMeasure: "Recused from every decision on this counterparty",
		MitigatedOn:       &applied,
	}, governanceNow)
	if !both.Mitigated {
		t.Error("a measure with an effective date should read as mitigated")
	}
	if both.Disclosed {
		t.Error("mitigation is not disclosure")
	}
}

func TestConflictReviewOverdueOncePastDue(t *testing.T) {
	governanceClock(t)

	due := daysBefore(12)
	view := describeConflict(models.ConflictOfInterest{
		IdentifiedOn: daysBefore(200),
		Status:       models.ConflictDisclosed,
		ReviewDue:    &due,
	}, governanceNow)

	if !view.ReviewOverdue {
		t.Error("a review due 12 days ago should be overdue")
	}
	if view.DaysToReview != -12 {
		t.Errorf("days to review = %d, want -12", view.DaysToReview)
	}
	if view.DaysOnFile != 200 {
		t.Errorf("days on file = %d, want 200", view.DaysOnFile)
	}
}

// A conflict that no longer exists is not chased for review, and its age is
// measured to the day it was retired.
func TestClosedConflictIsNotChasedForReview(t *testing.T) {
	governanceClock(t)

	due := daysBefore(30)
	closed := daysBefore(20)
	view := describeConflict(models.ConflictOfInterest{
		IdentifiedOn: daysBefore(120),
		Status:       models.ConflictClosed,
		ReviewDue:    &due,
		ClosedOn:     &closed,
	}, governanceNow)

	if view.ReviewOverdue {
		t.Error("a closed conflict should not be overdue review")
	}
	if view.Open {
		t.Error("a closed conflict should not read as open")
	}
	if view.DaysOnFile != 100 {
		t.Errorf("days on file = %d, want 100 (identified to closed)", view.DaysOnFile)
	}
}

// Dates read back from a date column arrive as full timestamps; the register
// must read them the same way every other date in this schema is read.
func TestGovernanceClocksTolerateTimestampDates(t *testing.T) {
	governanceClock(t)

	complaint := describeComplaint(models.Complaint{
		ReceivedOn: governanceNow.AddDate(0, 0, -95).Format("2006-01-02T15:04:05Z"),
		Status:     models.ComplaintInvestigating,
	}, governanceNow)
	if complaint.DaysOpen != 95 {
		t.Errorf("days open = %d, want 95 from a timestamp-shaped date", complaint.DaysOpen)
	}

	conflict := describeConflict(models.ConflictOfInterest{
		IdentifiedOn: governanceNow.AddDate(0, 0, -60).Format("2006-01-02T15:04:05Z"),
		Status:       models.ConflictDisclosed,
	}, governanceNow)
	if conflict.DaysOnFile != 60 {
		t.Errorf("days on file = %d, want 60 from a timestamp-shaped date", conflict.DaysOnFile)
	}
}
