package services

// The CMA returns calendar: when each return reg 40 lists is next due, who
// owns getting it filed, and whether it has gone. See
// models/cma_returns_calendar.go for the two tables this works from, and
// docs/GAP_ANALYSIS.md §3.17 for why nothing here existed until now.

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

/* ---- The six obligations reg 40 lists ----------------------------------- */

// cmaReturnTypeDefaults are reg 40's own words, turned into rows: "monthly
// capital adequacy, management accounts and portfolio reports within 15
// days; quarterly within 15 days; half-yearly within 30 days; annual within
// 3 months." Six return types, not five — the two monthly non-capital
// filings are each their own obligation, since each needs its own owner and
// its own due date even though the two happen to share a filing window.
var cmaReturnTypeDefaults = []models.CMAReturnType{
	{
		Code: "CAPITAL_ADEQUACY", Name: "Capital Adequacy", Frequency: models.CMAFrequencyMonthly,
		DueDays: new(15), LinkedReport: models.LinkedReportCapitalAdequacy, Active: true, SortOrder: 1,
	},
	{
		Code: "MANAGEMENT_ACCOUNTS", Name: "Management Accounts", Frequency: models.CMAFrequencyMonthly,
		DueDays: new(15), Active: true, SortOrder: 2,
	},
	{
		Code: "PORTFOLIO_REPORT", Name: "Portfolio Report", Frequency: models.CMAFrequencyMonthly,
		DueDays: new(15), Active: true, SortOrder: 3,
	},
	{
		Code: "QUARTERLY_RETURN", Name: "Quarterly Return", Frequency: models.CMAFrequencyQuarterly,
		DueDays: new(15), Active: true, SortOrder: 4,
	},
	{
		Code: "HALF_YEARLY_RETURN", Name: "Half-Yearly Return", Frequency: models.CMAFrequencyHalfYearly,
		DueDays: new(30), Active: true, SortOrder: 5,
	},
	{
		Code: "ANNUAL_RETURN", Name: "Annual Return", Frequency: models.CMAFrequencyAnnual,
		DueMonths: new(3), Active: true, SortOrder: 6,
	},
}

// EnsureCMAReturnTypesSeeded puts reg 40's six return types on file, once. A
// code already on file is left exactly as it stands — an active flag or a
// due-date window the business has since corrected is never overwritten by
// a restart, the same promise EnsureSettlementRulesSeeded makes its rows.
func EnsureCMAReturnTypesSeeded() {
	for _, returnType := range cmaReturnTypeDefaults {
		if err := DB.Where("code = ?", returnType.Code).FirstOrCreate(&returnType).Error; err != nil {
			panic(fmt.Sprintf("could not seed CMA return type %s: %v", returnType.Code, err))
		}
	}
}

/* ---- Generating the calendar --------------------------------------------- */

// cmaCalendarLookback and cmaCalendarLookahead bound how far RebuildCMAReturnsCalendar
// generates: far enough back that a period missed just before anyone thought
// to rebuild still gets an obligation and shows overdue, far enough ahead
// that a compliance officer can plan a quarter out.
const (
	cmaCalendarLookbackMonths  = 3
	cmaCalendarLookaheadMonths = 6
)

// CMACalendarRebuildResult is what one rebuild came to.
type CMACalendarRebuildResult struct {
	Created int `json:"created"`
	// Capital Adequacy obligations whose status moved because a CMAReport
	// now exists, or has moved on, for that period.
	Linked int `json:"linked"`
}

// RebuildCMAReturnsCalendar generates every obligation due to exist and
// links Capital Adequacy's to whatever CMAReport already covers that
// period. Safe to run as often as anyone likes: an obligation already on
// file is never recreated, and nothing here ever moves a status backwards
// or touches an owner, a submission or a sign-off once set.
func RebuildCMAReturnsCalendar(actor *models.User) (*CMACalendarRebuildResult, error) {
	var types []models.CMAReturnType
	if err := DB.Where("active = ?", true).Order("sort_order").Find(&types).Error; err != nil {
		return nil, err
	}

	now := time.Now()
	from := now.AddDate(0, -cmaCalendarLookbackMonths, 0)
	to := now.AddDate(0, cmaCalendarLookaheadMonths, 0)

	result := &CMACalendarRebuildResult{}
	for _, returnType := range types {
		for _, period := range periodsFor(returnType.Frequency, from, to) {
			created, err := ensureCMAObligation(returnType, period)
			if err != nil {
				return nil, err
			}
			if created {
				result.Created++
			}
		}
	}

	linked, err := linkCapitalAdequacyObligations()
	if err != nil {
		return nil, err
	}
	result.Linked = linked

	if actor != nil {
		RecordAudit(actor, AuditModuleReports, "Rebuilt the CMA returns calendar", now.Format(dateLayout),
			fmt.Sprintf("%d obligation(s) created, %d Capital Adequacy link(s) updated", result.Created, result.Linked))
	}
	return result, nil
}

// calendarPeriod is one period end a return type falls due on, before it is
// written as an obligation.
type calendarPeriod struct {
	Start string
	End   string
	Label string
}

// periodsFor is every period of one frequency whose end falls within
// [from, to] — the calendar months, quarters, half-years or years a
// rebuild needs to consider.
func periodsFor(frequency string, from, to time.Time) []calendarPeriod {
	periods := []calendarPeriod{}
	switch frequency {
	case models.CMAFrequencyMonthly:
		cursor := time.Date(from.Year(), from.Month(), 1, 0, 0, 0, 0, time.UTC)
		for !cursor.After(to) {
			end := cursor.AddDate(0, 1, 0).AddDate(0, 0, -1)
			periods = append(periods, calendarPeriod{
				Start: cursor.Format(dateLayout), End: end.Format(dateLayout),
				Label: cursor.Format("January 2006"),
			})
			cursor = cursor.AddDate(0, 1, 0)
		}
	case models.CMAFrequencyQuarterly:
		for year, quarter := quarterStart(from); !afterQuarter(year, quarter, to); year, quarter = nextQuarter(year, quarter) {
			start := time.Date(year, time.Month((quarter-1)*3+1), 1, 0, 0, 0, 0, time.UTC)
			end := start.AddDate(0, 3, 0).AddDate(0, 0, -1)
			periods = append(periods, calendarPeriod{
				Start: start.Format(dateLayout), End: end.Format(dateLayout),
				Label: fmt.Sprintf("Q%d %d", quarter, year),
			})
		}
	case models.CMAFrequencyHalfYearly:
		for year, half := from.Year(), halfOf(from); !afterHalf(year, half, to); year, half = nextHalf(year, half) {
			start := time.Date(year, time.Month((half-1)*6+1), 1, 0, 0, 0, 0, time.UTC)
			end := start.AddDate(0, 6, 0).AddDate(0, 0, -1)
			periods = append(periods, calendarPeriod{
				Start: start.Format(dateLayout), End: end.Format(dateLayout),
				Label: fmt.Sprintf("H%d %d", half, year),
			})
		}
	case models.CMAFrequencyAnnual:
		for year := from.Year(); year <= to.Year(); year++ {
			start := time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC)
			end := time.Date(year, time.December, 31, 0, 0, 0, 0, time.UTC)
			periods = append(periods, calendarPeriod{
				Start: start.Format(dateLayout), End: end.Format(dateLayout),
				Label: fmt.Sprintf("FY%d", year),
			})
		}
	}
	return periods
}

func quarterStart(from time.Time) (int, int) {
	return from.Year(), int(from.Month()-1)/3 + 1
}
func nextQuarter(year, quarter int) (int, int) {
	if quarter == 4 {
		return year + 1, 1
	}
	return year, quarter + 1
}
func afterQuarter(year, quarter int, to time.Time) bool {
	start := time.Date(year, time.Month((quarter-1)*3+1), 1, 0, 0, 0, 0, time.UTC)
	return start.After(to)
}

func halfOf(from time.Time) int {
	if from.Month() <= 6 {
		return 1
	}
	return 2
}
func nextHalf(year, half int) (int, int) {
	if half == 2 {
		return year + 1, 1
	}
	return year, 2
}
func afterHalf(year, half int, to time.Time) bool {
	start := time.Date(year, time.Month((half-1)*6+1), 1, 0, 0, 0, 0, time.UTC)
	return start.After(to)
}

// ensureCMAObligation writes one period's obligation if it does not already
// exist. Reports whether it created one, so a rebuild can say how much it
// actually did.
func ensureCMAObligation(returnType models.CMAReturnType, period calendarPeriod) (bool, error) {
	var existing models.CMAReturnObligation
	err := DB.Where("return_type_code = ? AND period_end = ?", returnType.Code, period.End).
		First(&existing).Error
	if err == nil {
		return false, nil
	}
	if err != gorm.ErrRecordNotFound {
		return false, err
	}

	dueDate, err := cmaDueDate(returnType, period.End)
	if err != nil {
		return false, err
	}

	obligation := models.CMAReturnObligation{
		ID: uuid.NewString(), ReturnTypeCode: returnType.Code,
		PeriodLabel: period.Label, PeriodStart: period.Start, PeriodEnd: period.End,
		DueDate: dueDate, Status: models.CMAReturnNotStarted,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := DB.Create(&obligation).Error; err != nil {
		return false, err
	}
	return true, nil
}

// cmaDueDate applies one return type's filing window to one period end.
func cmaDueDate(returnType models.CMAReturnType, periodEnd string) (string, error) {
	if returnType.DueMonths != nil {
		return addMonths(periodEnd, *returnType.DueMonths)
	}
	days := 0
	if returnType.DueDays != nil {
		days = *returnType.DueDays
	}
	end, err := time.Parse(dateLayout, periodEnd)
	if err != nil {
		return "", err
	}
	return end.AddDate(0, 0, days).Format(dateLayout), nil
}

// linkCapitalAdequacyObligations ties each Capital Adequacy obligation to
// whatever CMAReport now covers its period, and moves its status forward to
// match — never backward, and never once the obligation has been submitted:
// filing is this calendar's own event, and a report later reopened for
// correction must not un-submit something that already went out.
func linkCapitalAdequacyObligations() (int, error) {
	var obligations []models.CMAReturnObligation
	if err := DB.Where("return_type_code = ? AND status <> ?",
		"CAPITAL_ADEQUACY", models.CMAReturnSubmitted).Find(&obligations).Error; err != nil {
		return 0, err
	}
	if len(obligations) == 0 {
		return 0, nil
	}

	// Postgres returns a `date` column scanned into a Go string as a full
	// timestamp ("2026-08-31T00:00:00Z"), the same quirk
	// services/expected_income.go works around on every read — normalised
	// here so a period end compares equal to itself regardless of which
	// table it was just read off.
	periods := make([]string, 0, len(obligations))
	for _, obligation := range obligations {
		periods = append(periods, normaliseDate(obligation.PeriodEnd))
	}
	var reports []models.CMAReport
	if err := DB.Where("period_end IN ?", periods).Find(&reports).Error; err != nil {
		return 0, err
	}
	byPeriod := make(map[string]models.CMAReport, len(reports))
	for _, report := range reports {
		byPeriod[normaliseDate(report.PeriodEnd)] = report
	}

	linked := 0
	for _, obligation := range obligations {
		report, found := byPeriod[normaliseDate(obligation.PeriodEnd)]
		if !found {
			continue
		}
		status := models.CMAReturnInProgress
		if report.Status == models.CMAReportApproved {
			status = models.CMAReturnPrepared
		}
		if obligation.CMAReportID != nil && *obligation.CMAReportID == report.ID && obligation.Status == status {
			continue
		}
		reportID := report.ID
		if err := DB.Model(&models.CMAReturnObligation{}).Where("id = ?", obligation.ID).
			Updates(map[string]any{
				"cma_report_id": reportID, "status": status, "updated_at": time.Now(),
			}).Error; err != nil {
			return linked, err
		}
		linked++
	}
	return linked, nil
}

/* ---- Owning, submitting and signing off ---------------------------------- */

// SetCMAReturnOwner names who is responsible for getting one obligation
// filed.
func SetCMAReturnOwner(actor *models.User, obligationID string, ownerUserID int64) (*models.CMAReturnObligation, error) {
	obligation, err := getCMAReturnObligation(obligationID)
	if err != nil {
		return nil, err
	}
	var owner models.User
	if err := DB.Where("id = ?", ownerUserID).First(&owner).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, BadRequest("That user does not exist")
		}
		return nil, err
	}

	if err := DB.Model(&models.CMAReturnObligation{}).Where("id = ?", obligation.ID).
		Updates(map[string]any{"owner_user_id": ownerUserID, "updated_at": time.Now()}).Error; err != nil {
		return nil, err
	}
	obligation.OwnerUserID = &ownerUserID

	RecordAudit(actor, AuditModuleReports, "Assigned the owner of a CMA return",
		obligation.PeriodLabel+" "+obligation.ReturnTypeCode, owner.Name)
	return obligation, nil
}

// MarkCMAReturnInProgress moves a non-Capital-Adequacy obligation off
// NOT_STARTED. Capital Adequacy's own status tracks its CMAReport instead —
// see linkCapitalAdequacyObligations — and is not for this to move.
func MarkCMAReturnInProgress(actor *models.User, obligationID string) (*models.CMAReturnObligation, error) {
	obligation, err := getCMAReturnObligation(obligationID)
	if err != nil {
		return nil, err
	}
	if obligation.ReturnTypeCode == models.LinkedReportCapitalAdequacy {
		return nil, BadRequest("Capital Adequacy's status follows its own report — open or advance that instead")
	}
	if obligation.Status == models.CMAReturnSubmitted {
		return nil, Conflict("This return has already been submitted")
	}

	if err := DB.Model(&models.CMAReturnObligation{}).Where("id = ?", obligation.ID).
		Updates(map[string]any{"status": models.CMAReturnInProgress, "updated_at": time.Now()}).Error; err != nil {
		return nil, err
	}
	obligation.Status = models.CMAReturnInProgress
	RecordAudit(actor, AuditModuleReports, "Started a CMA return",
		obligation.PeriodLabel+" "+obligation.ReturnTypeCode, "")
	return obligation, nil
}

// SubmitCMAReturnInput is what filing with the regulator is recorded on —
// the advice, not a computed figure: nothing in this system observes the
// CMA's own portal.
type SubmitCMAReturnInput struct {
	SubmittedOn string `json:"submitted_on"`
	Reference   string `json:"reference"`
	Note        string `json:"note"`
}

// SubmitCMAReturn records that a return has gone out.
func SubmitCMAReturn(actor *models.User, obligationID string, input SubmitCMAReturnInput) (*models.CMAReturnObligation, error) {
	obligation, err := getCMAReturnObligation(obligationID)
	if err != nil {
		return nil, err
	}
	if obligation.Status == models.CMAReturnSubmitted {
		return nil, Conflict("This return has already been submitted")
	}
	submittedOn, err := requiredDate(input.SubmittedOn)
	if err != nil {
		return nil, err
	}
	submittedAt, err := time.Parse(dateLayout, submittedOn)
	if err != nil {
		return nil, BadRequest("submitted_on must be a date formatted YYYY-MM-DD")
	}

	actorID := actor.ID
	if err := DB.Model(&models.CMAReturnObligation{}).Where("id = ?", obligation.ID).
		Updates(map[string]any{
			"status": models.CMAReturnSubmitted, "submitted_at": submittedAt,
			"submitted_by_user": actorID, "submitted_note": strings.TrimSpace(input.Note),
			"submission_reference": strings.TrimSpace(input.Reference), "updated_at": time.Now(),
		}).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleReports, "Submitted a CMA return",
		obligation.PeriodLabel+" "+obligation.ReturnTypeCode,
		fmt.Sprintf("Filed %s%s", submittedOn, refSuffix(input.Reference)))
	return GetCMAReturnObligation(obligation.ID)
}

func refSuffix(reference string) string {
	reference = strings.TrimSpace(reference)
	if reference == "" {
		return ""
	}
	return ", reference " + reference
}

// SignOffCMAReturn is the one signature the five return types besides
// Capital Adequacy get — that stands in reg 40's own "due dates and
// sign-off," the same way CMAReport's own preparer/approver pair does for
// the return that already carries one. A return has to have gone out before
// anyone can sign off that it did, and the signer cannot be whoever
// submitted it: the same maker-checker separation every posting in this
// system runs on.
func SignOffCMAReturn(actor *models.User, obligationID string) (*models.CMAReturnObligation, error) {
	obligation, err := getCMAReturnObligation(obligationID)
	if err != nil {
		return nil, err
	}
	if obligation.Status != models.CMAReturnSubmitted {
		return nil, Conflict("Nothing to sign off until the return has been submitted")
	}
	if obligation.SignedOffAt != nil {
		return nil, Conflict("This return has already been signed off")
	}
	if obligation.SubmittedByUser != nil && *obligation.SubmittedByUser == actor.ID {
		return nil, Forbidden("Whoever submitted a return cannot also sign it off")
	}

	now := time.Now()
	actorID := actor.ID
	if err := DB.Model(&models.CMAReturnObligation{}).Where("id = ?", obligation.ID).
		Updates(map[string]any{
			"signed_off_at": now, "signed_off_by_user": actorID, "updated_at": now,
		}).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleReports, "Signed off a CMA return",
		obligation.PeriodLabel+" "+obligation.ReturnTypeCode, "")
	return GetCMAReturnObligation(obligation.ID)
}

func getCMAReturnObligation(id string) (*models.CMAReturnObligation, error) {
	var obligation models.CMAReturnObligation
	if err := DB.Where("id = ?", id).First(&obligation).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("CMA return obligation not found")
		}
		return nil, err
	}
	// The same `date`-column-scanned-into-a-string quirk BuildCMAReturnsCalendar
	// works around: normalised here so every path that hands one of these
	// back — not only the list endpoint — returns a plain YYYY-MM-DD rather
	// than a full timestamp.
	obligation.PeriodStart = normaliseDate(obligation.PeriodStart)
	obligation.PeriodEnd = normaliseDate(obligation.PeriodEnd)
	obligation.DueDate = normaliseDate(obligation.DueDate)
	return &obligation, nil
}

// GetCMAReturnObligation is the same lookup, exported for a handler that
// wants the row back after a mutation.
func GetCMAReturnObligation(id string) (*models.CMAReturnObligation, error) {
	return getCMAReturnObligation(id)
}

/* ---- Reading the calendar ------------------------------------------------ */

// CMAReturnLine is one obligation, with enough on it to read on a calendar
// without opening anything.
type CMAReturnLine struct {
	ID             string `json:"id"`
	ReturnTypeCode string `json:"return_type_code"`
	ReturnTypeName string `json:"return_type_name"`
	Frequency      string `json:"frequency"`
	PeriodLabel    string `json:"period_label"`
	PeriodEnd      string `json:"period_end"`
	DueDate        string `json:"due_date"`
	Status         string `json:"status"`

	OwnerUserID *int64 `json:"owner_user_id,omitempty"`
	OwnerName   string `json:"owner_name,omitempty"`

	CMAReportID *string `json:"cma_report_id,omitempty"`

	SubmittedAt         string `json:"submitted_at,omitempty"`
	SubmittedByName     string `json:"submitted_by_name,omitempty"`
	SubmissionReference string `json:"submission_reference,omitempty"`

	SignedOffAt     string `json:"signed_off_at,omitempty"`
	SignedOffByName string `json:"signed_off_by_name,omitempty"`

	// Past its due date with no SUBMITTED status — the state a calendar
	// exists to surface.
	Overdue bool `json:"overdue"`
}

// CMAReturnsCalendar is every obligation in a window, with the overdue and
// upcoming counts a compliance screen opens on.
type CMAReturnsCalendar struct {
	From string `json:"from"`
	To   string `json:"to"`

	Total    int `json:"total"`
	Overdue  int `json:"overdue"`
	Upcoming int `json:"upcoming"`

	Lines []CMAReturnLine `json:"lines"`
}

// CMAReturnsCalendarQuery narrows the calendar. Every field is optional.
type CMAReturnsCalendarQuery struct {
	From             string
	To               string
	ReturnTypeCode   string
	IncludeSubmitted bool
}

// BuildCMAReturnsCalendar reads the obligations back, earliest due date
// first.
func BuildCMAReturnsCalendar(query CMAReturnsCalendarQuery) (*CMAReturnsCalendar, error) {
	from := normaliseDate(strings.TrimSpace(query.From))
	to := normaliseDate(strings.TrimSpace(query.To))

	lookup := DB.Model(&models.CMAReturnObligation{})
	if from != "" {
		lookup = lookup.Where("due_date >= ?", from)
	}
	if to != "" {
		lookup = lookup.Where("due_date <= ?", to)
	}
	if code := strings.TrimSpace(query.ReturnTypeCode); code != "" {
		lookup = lookup.Where("return_type_code = ?", strings.ToUpper(code))
	}
	if !query.IncludeSubmitted {
		lookup = lookup.Where("status <> ?", models.CMAReturnSubmitted)
	}

	var obligations []models.CMAReturnObligation
	if err := lookup.Order("due_date").Find(&obligations).Error; err != nil {
		return nil, err
	}

	types, err := cmaReturnTypesByCode()
	if err != nil {
		return nil, err
	}
	names, err := userNameLookup()
	if err != nil {
		return nil, err
	}

	calendar := &CMAReturnsCalendar{From: from, To: to, Lines: []CMAReturnLine{}}
	today := time.Now().Format(dateLayout)

	for _, obligation := range obligations {
		returnType := types[obligation.ReturnTypeCode]
		periodEnd := normaliseDate(obligation.PeriodEnd)
		dueDate := normaliseDate(obligation.DueDate)
		line := CMAReturnLine{
			ID: obligation.ID, ReturnTypeCode: obligation.ReturnTypeCode,
			ReturnTypeName: returnType.Name, Frequency: returnType.Frequency,
			PeriodLabel: obligation.PeriodLabel, PeriodEnd: periodEnd,
			DueDate: dueDate, Status: obligation.Status, CMAReportID: obligation.CMAReportID,
			SubmissionReference: obligation.SubmissionReference,
			Overdue:             obligation.Status != models.CMAReturnSubmitted && dueDate < today,
		}

		if obligation.OwnerUserID != nil {
			line.OwnerUserID = obligation.OwnerUserID
			line.OwnerName = names[*obligation.OwnerUserID]
		}
		if obligation.SubmittedAt != nil {
			line.SubmittedAt = obligation.SubmittedAt.Format(dateLayout)
		}
		if obligation.SubmittedByUser != nil {
			line.SubmittedByName = names[*obligation.SubmittedByUser]
		}
		if obligation.SignedOffAt != nil {
			line.SignedOffAt = obligation.SignedOffAt.Format(dateLayout)
		}
		if obligation.SignedOffByUser != nil {
			line.SignedOffByName = names[*obligation.SignedOffByUser]
		}

		calendar.Total++
		if line.Overdue {
			calendar.Overdue++
		} else if obligation.Status != models.CMAReturnSubmitted {
			calendar.Upcoming++
		}
		calendar.Lines = append(calendar.Lines, line)
	}

	sort.SliceStable(calendar.Lines, func(i, j int) bool { return calendar.Lines[i].DueDate < calendar.Lines[j].DueDate })
	return calendar, nil
}

// ListCMAReturnTypes is the six obligations on file, for a filter dropdown.
func ListCMAReturnTypes() ([]models.CMAReturnType, error) {
	var types []models.CMAReturnType
	if err := DB.Where("active = ?", true).Order("sort_order").Find(&types).Error; err != nil {
		return nil, err
	}
	return types, nil
}

func cmaReturnTypesByCode() (map[string]models.CMAReturnType, error) {
	var types []models.CMAReturnType
	if err := DB.Find(&types).Error; err != nil {
		return nil, err
	}
	byCode := make(map[string]models.CMAReturnType, len(types))
	for _, returnType := range types {
		byCode[returnType.Code] = returnType
	}
	return byCode, nil
}
