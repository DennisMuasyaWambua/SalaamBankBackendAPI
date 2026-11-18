package services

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

// The investment property module. It owns the asset register, the tenants
// and their leases, and the valuation history; rent is billed through the
// receivables ledger and property costs through payables, so those two
// screens read the accounting tables through the links the invoice and bill
// carry rather than keeping figures of their own.

/* ---- Lease terms ---- */

// Lease lifecycle, read off the dates against today.
const (
	LeaseUpcoming = "UPCOMING"
	LeaseActive   = "ACTIVE"
	LeaseExpired  = "EXPIRED"
)

// periodsPerYear is how many rent bills a year each frequency produces.
var periodsPerYear = map[string]int{
	models.RentMonthly:    12,
	models.RentQuarterly:  4,
	models.RentSemiAnnual: 2,
	models.RentAnnual:     1,
}

// leaseStatus places a lease against a date. Both bounds are inclusive: a
// lease is active on its first and its last day.
func leaseStatus(start, end string, today time.Time) string {
	day := today.Format(dateLayout)
	switch {
	case day < start:
		return LeaseUpcoming
	case day > end:
		return LeaseExpired
	default:
		return LeaseActive
	}
}

// leaseEndFromTerm is start date + term in months − 1 day, the spec's own
// formula for keeping the end date in step with the term.
func leaseEndFromTerm(start string, termMonths int) (string, error) {
	parsed, err := time.Parse(dateLayout, start)
	if err != nil {
		return "", err
	}
	return parsed.AddDate(0, termMonths, -1).Format(dateLayout), nil
}

// leaseTermFromDates is the whole months between start and end, rounded
// down — the spec's own formula for reading a term back off an end date.
func leaseTermFromDates(start, end string) (int, error) {
	s, err := time.Parse(dateLayout, start)
	if err != nil {
		return 0, err
	}
	e, err := time.Parse(dateLayout, end)
	if err != nil {
		return 0, err
	}
	// The day after the end date is where the next term would start, so
	// counting whole months to there is what makes a term of exactly N
	// months land on N rather than N-1.
	e = e.AddDate(0, 0, 1)
	months := (e.Year()-s.Year())*12 + int(e.Month()-s.Month())
	if e.Day() < s.Day() {
		months--
	}
	if months < 0 {
		months = 0
	}
	return months, nil
}

// rentPerPeriod is the rent one bill carries for a lease.
func rentPerPeriod(annualRent float64, frequency string) float64 {
	periods := periodsPerYear[frequency]
	if periods == 0 {
		return round2(annualRent)
	}
	return round2(annualRent / float64(periods))
}

/* ---- Summary ---- */

// PropertySummary is the figures behind the module's KPI cards.
type PropertySummary struct {
	Properties        int64   `json:"properties"`
	InvestmentBalance float64 `json:"investment_balance"` // current value of every property
	AcquisitionValue  float64 `json:"acquisition_value"`
	Tenants           int64   `json:"tenants"`
	ActiveLeases      int64   `json:"active_leases"`
	// Annual rent under every active lease.
	AnnualRentRoll float64 `json:"annual_rent_roll"`
	// Rent invoices raised this calendar year, what has been received against
	// them, and what is still owed on every open rent invoice of any year.
	RentBilledYTD    float64 `json:"rent_billed_ytd"`
	RentCollectedYTD float64 `json:"rent_collected_ytd"`
	RentOutstanding  float64 `json:"rent_outstanding"`
	// Property costs entered this calendar year, and rent billed less costs.
	ExpensesYTD        float64 `json:"expenses_ytd"`
	NetRentalIncomeYTD float64 `json:"net_rental_income_ytd"`
}

// propertyTotalValue is what a property is actually carried at — the price
// paid plus whatever else it cost to get onto the register (legal fees,
// stamp duty, agency fees…), the same "Total Value at Acquisition" the
// register itself shows. Every figure the app calls this property's AUM —
// the summary card, the dashboard's TotalAUM, the property allocation
// slice, the custodian breakdown, the drilldown behind all three — reads
// this, not AcquisitionValue alone, so none of them silently excludes a
// cost the register otherwise counts.
func propertyTotalValue(property models.Property) float64 {
	return round2(property.AcquisitionValue + property.OtherCosts)
}

func BuildPropertySummary() (*PropertySummary, error) {
	summary := &PropertySummary{}
	now := time.Now()
	year := now.Format("2006")

	var values struct {
		Count       int64   `gorm:"column:count"`
		Current     float64 `gorm:"column:current"`
		Acquisition float64 `gorm:"column:acquisition"`
	}
	if err := DB.Model(&models.Property{}).
		Select("COUNT(*) AS count, COALESCE(SUM(current_value), 0) AS current, COALESCE(SUM(acquisition_value + other_costs), 0) AS acquisition").
		Scan(&values).Error; err != nil {
		return nil, err
	}
	summary.Properties = values.Count
	summary.InvestmentBalance = round2(values.Current)
	summary.AcquisitionValue = round2(values.Acquisition)

	if err := DB.Model(&models.Tenant{}).Count(&summary.Tenants).Error; err != nil {
		return nil, err
	}

	leases, err := loadLeases()
	if err != nil {
		return nil, err
	}
	for _, lease := range leases {
		if leaseStatus(lease.StartDate, lease.EndDate, now) == LeaseActive {
			summary.ActiveLeases++
			summary.AnnualRentRoll += lease.AnnualRent
		}
	}
	summary.AnnualRentRoll = round2(summary.AnnualRentRoll)

	invoices, err := loadRentInvoices()
	if err != nil {
		return nil, err
	}
	for _, invoice := range invoices {
		if strings.HasPrefix(invoice.IssueDate, year) {
			summary.RentBilledYTD += invoice.Amount
			summary.RentCollectedYTD += invoice.Paid
		}
		if invoice.Status != models.BillingPaid {
			summary.RentOutstanding += invoice.Amount - invoice.Paid
		}
	}
	summary.RentBilledYTD = round2(summary.RentBilledYTD)
	summary.RentCollectedYTD = round2(summary.RentCollectedYTD)
	summary.RentOutstanding = round2(summary.RentOutstanding)

	bills, err := loadPropertyBills()
	if err != nil {
		return nil, err
	}
	for _, bill := range bills {
		if strings.HasPrefix(bill.IssueDate, year) {
			summary.ExpensesYTD += bill.Amount
		}
	}
	summary.ExpensesYTD = round2(summary.ExpensesYTD)
	summary.NetRentalIncomeYTD = round2(summary.RentBilledYTD - summary.ExpensesYTD)

	return summary, nil
}

/* ---- Properties ---- */

// PropertyRow is a property with the figures the register shows beside it.
type PropertyRow struct {
	models.Property
	// Leases active today, and the tenants under them.
	ActiveLeases int64    `json:"active_leases"`
	Tenants      []string `json:"tenants"`
	// Rent received against this year's invoices on the property.
	RentYTD float64 `json:"rent_ytd"`

	// Sum of leased area on today's active leases, and what that leaves of
	// the lettable area — zero and the full lettable area respectively where
	// nothing is let. OccupancyPct is nil where LettableAreaSqft is blank:
	// occupancy cannot be calculated and is left as entered, per the spec.
	LeasedAreaSqft float64  `json:"leased_area_sqft"`
	VacantAreaSqft float64  `json:"vacant_area_sqft"`
	OccupancyPct   *float64 `json:"occupancy_pct"`
}

// occupiedAreaOn is the leased area on a property's active leases today,
// excluding the named lease — so a lease being resized or renewed checks
// itself against every other lease, not against its own current footprint.
func occupiedAreaOn(leases []models.Lease, propertyID, excludeLeaseID string, now time.Time) float64 {
	var area float64
	for _, lease := range leases {
		if lease.PropertyID != propertyID || lease.ID == excludeLeaseID {
			continue
		}
		if leaseStatus(lease.StartDate, lease.EndDate, now) == LeaseActive {
			area += lease.AreaSqft
		}
	}
	return area
}

// occupancyFor turns a property's lettable area and what is leased on it
// into the occupancy %, capped at 100, and the vacant area left over.
// OccupancyPct comes back nil where lettable area is blank, per the spec.
func occupancyFor(lettableArea, leasedArea float64) (vacant float64, occupancy *float64) {
	vacant = round2(lettableArea - leasedArea)
	if vacant < 0 {
		vacant = 0
	}
	if lettableArea <= 0 {
		return vacant, nil
	}
	pct := round2(leasedArea / lettableArea * 100)
	if pct > 100 {
		pct = 100
	}
	return vacant, &pct
}

func ListProperties() ([]PropertyRow, error) {
	var properties []models.Property
	if err := DB.Order("name").Find(&properties).Error; err != nil {
		return nil, err
	}

	leases, err := loadLeases()
	if err != nil {
		return nil, err
	}
	tenantNames, err := tenantNameLookup()
	if err != nil {
		return nil, err
	}
	invoices, err := loadRentInvoices()
	if err != nil {
		return nil, err
	}

	now := time.Now()
	year := now.Format("2006")
	activeByProperty := make(map[string][]string)
	for _, lease := range leases {
		if leaseStatus(lease.StartDate, lease.EndDate, now) == LeaseActive {
			activeByProperty[lease.PropertyID] = append(activeByProperty[lease.PropertyID], tenantNames[lease.TenantID])
		}
	}
	rentByProperty := make(map[string]float64)
	for _, invoice := range invoices {
		if invoice.PropertyID != nil && strings.HasPrefix(invoice.IssueDate, year) {
			rentByProperty[*invoice.PropertyID] += invoice.Paid
		}
	}

	rows := make([]PropertyRow, 0, len(properties))
	for _, property := range properties {
		normalisePropertyDates(&property)
		tenants := activeByProperty[property.ID]
		if tenants == nil {
			tenants = []string{}
		}
		leasedArea := occupiedAreaOn(leases, property.ID, "", now)
		vacant, occupancy := occupancyFor(property.LettableAreaSqft, leasedArea)
		rows = append(rows, PropertyRow{
			Property:       property,
			ActiveLeases:   int64(len(tenants)),
			Tenants:        tenants,
			RentYTD:        round2(rentByProperty[property.ID]),
			LeasedAreaSqft: round2(leasedArea),
			VacantAreaSqft: vacant,
			OccupancyPct:   occupancy,
		})
	}
	return rows, nil
}

// PropertyTypes is what a building may be registered as, in the order the
// register offers them.
var PropertyTypes = []string{
	models.PropertyOffice,
	models.PropertyRetail,
	models.PropertyIndustrial,
	models.PropertyResidential,
	models.PropertyLand,
	models.PropertyMixedUse,
}

// PropertyHoldings is how the title may be held.
var PropertyHoldings = []string{
	models.HeldBySPV,
	models.HeldByNominee,
	models.HeldByBank,
	models.HeldByClient,
}

func isOneOf(value string, allowed []string) bool {
	for _, option := range allowed {
		if option == value {
			return true
		}
	}
	return false
}

// nextPropertyReference draws PROP-0001 upward. It reads the highest
// reference in use rather than counting rows, so a property removed before
// it was ever let cannot hand its number to the next one registered.
func nextPropertyReference() (string, error) {
	var references []string
	if err := DB.Model(&models.Property{}).
		Where("reference IS NOT NULL AND reference <> ''").
		Pluck("reference", &references).Error; err != nil {
		return "", err
	}
	highest := 0
	for _, reference := range references {
		var drawn int
		if _, err := fmt.Sscanf(reference, "PROP-%d", &drawn); err == nil && drawn > highest {
			highest = drawn
		}
	}
	return fmt.Sprintf("PROP-%04d", highest+1), nil
}

// addMonths is a date moved on by whole months — what a next-valuation date
// a year out is worked out with.
func addMonths(date string, months int) (string, error) {
	parsed, err := time.Parse(dateLayout, date)
	if err != nil {
		return "", err
	}
	return parsed.AddDate(0, months, 0).Format(dateLayout), nil
}

type CreatePropertyInput struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Location    string `json:"location"`
	TitleNumber string `json:"title_number"`
	// What occupancy % and a lease's vacant-area check are worked out
	// against.
	LettableAreaSqft float64 `json:"lettable_area_sqft"`

	// Acquisition. The date and the value are both required: the value is
	// the cost basis every return on the asset is measured from.
	AcquisitionDate  string  `json:"acquisition_date"`
	Currency         string  `json:"currency"`
	AcquisitionValue float64 `json:"acquisition_value"`
	// Legal fees, stamp duty, agency fees — whatever else it cost to get the
	// property onto the register, over and above AcquisitionValue.
	OtherCosts float64 `json:"other_costs"`
	HeldBy     string  `json:"held_by"`
	// Blank is the fund itself rather than any one mandate.
	PortfolioID string `json:"portfolio_id"`

	// Valuation. Defaults to the acquisition value and date: a property is
	// worth what was paid for it, on the day it was paid for, until a
	// valuer says otherwise.
	CurrentValue  float64 `json:"current_value"`
	ValuationDate string  `json:"valuation_date"`
	Valuer        string  `json:"valuer"`
	// Left empty this falls 12 months after the valuation date.
	NextValuation string `json:"next_valuation"`
}

func CreateProperty(actor *models.User, input CreatePropertyInput) (*models.Property, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, BadRequest("Property name is required")
	}
	if len(name) > 200 {
		return nil, BadRequest("Property name must be 200 characters or fewer")
	}
	location := strings.TrimSpace(input.Location)
	if location == "" {
		return nil, BadRequest("The property's location is required")
	}

	propertyType := strings.TrimSpace(input.Type)
	if propertyType == "" {
		propertyType = models.PropertyOffice
	}
	if !isOneOf(propertyType, PropertyTypes) {
		return nil, BadRequest("Property type must be one of " + strings.Join(PropertyTypes, ", "))
	}
	heldBy := strings.TrimSpace(input.HeldBy)
	if heldBy == "" {
		heldBy = models.HeldBySPV
	}
	if !isOneOf(heldBy, PropertyHoldings) {
		return nil, BadRequest("Held by must be one of " + strings.Join(PropertyHoldings, ", "))
	}

	// The acquisition value is the cost basis every return on the asset is
	// measured from, so it is required rather than defaulted to nothing.
	acquisitionDate, err := requiredDate(input.AcquisitionDate)
	if err != nil {
		return nil, err
	}
	if input.AcquisitionValue <= 0 {
		return nil, BadRequest("The acquisition value must be greater than zero")
	}
	if input.OtherCosts < 0 {
		return nil, BadRequest("Other costs cannot be negative")
	}
	if input.CurrentValue < 0 {
		return nil, BadRequest("Values cannot be negative")
	}
	if input.LettableAreaSqft < 0 {
		return nil, BadRequest("Lettable area cannot be negative")
	}

	// A property is worth what was paid for it, on the day it was paid for,
	// until a valuer says otherwise.
	current := input.CurrentValue
	if current == 0 {
		current = input.AcquisitionValue
	}
	valuationDate := strings.TrimSpace(input.ValuationDate)
	if valuationDate == "" {
		valuationDate = acquisitionDate
	}
	valuationDate, err = requiredDate(valuationDate)
	if err != nil {
		return nil, err
	}
	// Left empty, the next valuation falls 12 months after this one.
	nextValuationDate := strings.TrimSpace(input.NextValuation)
	if nextValuationDate == "" {
		if nextValuationDate, err = addMonths(valuationDate, 12); err != nil {
			return nil, BadRequest("The valuation date is not a date a year can be counted from")
		}
	}
	nextValuation, err := optionalDate(nextValuationDate)
	if err != nil {
		return nil, err
	}

	var portfolioID *string
	if chosen := strings.TrimSpace(input.PortfolioID); chosen != "" {
		var exists int64
		if err := DB.Model(&models.Portfolio{}).Where("id = ?", chosen).Count(&exists).Error; err != nil {
			return nil, err
		}
		if exists == 0 {
			return nil, NotFound("Portfolio not found")
		}
		portfolioID = &chosen
	}

	var clash models.Property
	err = DB.Where("lower(name) = lower(?)", name).First(&clash).Error
	if err == nil {
		return nil, Conflict("A property named " + clash.Name + " already exists")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	reference, err := nextPropertyReference()
	if err != nil {
		return nil, err
	}

	now := time.Now()
	property := models.Property{
		ID:               uuid.NewString(),
		Reference:        reference,
		Name:             name,
		Type:             propertyType,
		Location:         location,
		TitleNumber:      strings.TrimSpace(input.TitleNumber),
		AcquisitionValue: round2(input.AcquisitionValue),
		OtherCosts:       round2(input.OtherCosts),
		Currency:         currencyOrBase(input.Currency),
		AcquisitionDate:  &acquisitionDate,
		HeldBy:           heldBy,
		PortfolioID:      portfolioID,
		CurrentValue:     round2(current),
		ValuationDate:    &valuationDate,
		Valuer:           strings.TrimSpace(input.Valuer),
		NextValuation:    nextValuation,
		LettableAreaSqft: round2(input.LettableAreaSqft),
		CreatedBy:        actor.ID,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&property).Error; err != nil {
			return err
		}
		// The first valuation is implicit in registering the property: it
		// moves from the acquisition value to the market value entered, on
		// the date the valuation itself carries.
		return tx.Create(&models.PropertyValuation{
			ID:            uuid.NewString(),
			PropertyID:    property.ID,
			ValuationDate: valuationDate,
			Valuer:        property.Valuer,
			PreviousValue: property.AcquisitionValue,
			CurrentValue:  property.CurrentValue,
			NextValuation: nextValuation,
			CreatedBy:     actor.ID,
			CreatedAt:     now,
		}).Error
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleProperty, "Added property", property.Reference+" "+property.Name,
		property.Type+" at "+property.Location+", acquired at "+plainAmount(property.AcquisitionValue)+
			", valued at "+plainAmount(property.CurrentValue))
	return &property, nil
}

// UpdatePropertyInput carries every field CreatePropertyInput does — the
// same form, correcting instead of registering. A later Add Valuation still
// remains the way a *new* valuation is recorded over time, with its own
// history row; this only corrects what the register currently reads,
// including a first figure keyed in wrongly at registration. The valuation
// history already on file is never rewritten — see RecordValuation.
type UpdatePropertyInput struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Location    string `json:"location"`
	TitleNumber string `json:"title_number"`
	// What occupancy % and a lease's vacant-area check are worked out
	// against.
	LettableAreaSqft float64 `json:"lettable_area_sqft"`

	// The cost basis every return on the asset is measured from.
	AcquisitionDate  string  `json:"acquisition_date"`
	Currency         string  `json:"currency"`
	AcquisitionValue float64 `json:"acquisition_value"`
	// Legal fees, stamp duty, agency fees — whatever else it cost to get the
	// property onto the register, over and above AcquisitionValue.
	OtherCosts float64 `json:"other_costs"`
	HeldBy     string  `json:"held_by"`
	// Blank is the fund itself rather than any one mandate.
	PortfolioID string `json:"portfolio_id"`

	// What the property currently reads as being worth, and the valuation
	// it was last read from. Defaults the same way CreatePropertyInput's do
	// where left blank.
	CurrentValue  float64 `json:"current_value"`
	ValuationDate string  `json:"valuation_date"`
	Valuer        string  `json:"valuer"`
	NextValuation string  `json:"next_valuation"`
}

// UpdateProperty corrects every detail on a property already on file — the
// same fields CreateProperty captures, including what it currently reads as
// worth. It moves CurrentValue directly rather than through a new
// PropertyValuation row: this is a correction of the register's own figure,
// not a new valuation event, so the valuation history already on file is
// left exactly as recorded. Recording an actual new valuation over time
// still belongs to RecordValuation.
func UpdateProperty(actor *models.User, propertyID string, input UpdatePropertyInput) (*models.Property, error) {
	property, err := getProperty(propertyID)
	if err != nil {
		return nil, err
	}

	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, BadRequest("Property name is required")
	}
	if len(name) > 200 {
		return nil, BadRequest("Property name must be 200 characters or fewer")
	}
	location := strings.TrimSpace(input.Location)
	if location == "" {
		return nil, BadRequest("The property's location is required")
	}

	propertyType := strings.TrimSpace(input.Type)
	if propertyType == "" {
		propertyType = models.PropertyOffice
	}
	if !isOneOf(propertyType, PropertyTypes) {
		return nil, BadRequest("Property type must be one of " + strings.Join(PropertyTypes, ", "))
	}
	heldBy := strings.TrimSpace(input.HeldBy)
	if heldBy == "" {
		heldBy = models.HeldBySPV
	}
	if !isOneOf(heldBy, PropertyHoldings) {
		return nil, BadRequest("Held by must be one of " + strings.Join(PropertyHoldings, ", "))
	}

	acquisitionDate, err := requiredDate(input.AcquisitionDate)
	if err != nil {
		return nil, err
	}
	if input.AcquisitionValue <= 0 {
		return nil, BadRequest("The acquisition value must be greater than zero")
	}
	if input.OtherCosts < 0 {
		return nil, BadRequest("Other costs cannot be negative")
	}
	if input.CurrentValue < 0 {
		return nil, BadRequest("Values cannot be negative")
	}
	if input.LettableAreaSqft < 0 {
		return nil, BadRequest("Lettable area cannot be negative")
	}

	// A property is worth what was paid for it, on the day it was paid for,
	// until a valuer says otherwise — the same default CreateProperty
	// applies, for an edit that clears the current value rather than
	// correcting it.
	current := input.CurrentValue
	if current == 0 {
		current = input.AcquisitionValue
	}
	valuationDate := strings.TrimSpace(input.ValuationDate)
	if valuationDate == "" {
		valuationDate = acquisitionDate
	}
	valuationDate, err = requiredDate(valuationDate)
	if err != nil {
		return nil, err
	}
	nextValuationDate := strings.TrimSpace(input.NextValuation)
	if nextValuationDate == "" {
		if nextValuationDate, err = addMonths(valuationDate, 12); err != nil {
			return nil, BadRequest("The valuation date is not a date a year can be counted from")
		}
	}
	nextValuation, err := optionalDate(nextValuationDate)
	if err != nil {
		return nil, err
	}

	var portfolioID *string
	if chosen := strings.TrimSpace(input.PortfolioID); chosen != "" {
		var exists int64
		if err := DB.Model(&models.Portfolio{}).Where("id = ?", chosen).Count(&exists).Error; err != nil {
			return nil, err
		}
		if exists == 0 {
			return nil, NotFound("Portfolio not found")
		}
		portfolioID = &chosen
	}

	var clash models.Property
	err = DB.Where("lower(name) = lower(?) AND id <> ?", name, property.ID).First(&clash).Error
	if err == nil {
		return nil, Conflict("A property named " + clash.Name + " already exists")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	before := fmt.Sprintf("%s at %s, acquired at %s, valued at %s",
		property.Type, property.Location, plainAmount(property.AcquisitionValue), plainAmount(property.CurrentValue))

	updates := map[string]any{
		"name":               name,
		"type":               propertyType,
		"location":           location,
		"title_number":       strings.TrimSpace(input.TitleNumber),
		"lettable_area_sqft": round2(input.LettableAreaSqft),
		"acquisition_date":   acquisitionDate,
		"currency":           currencyOrBase(input.Currency),
		"acquisition_value":  round2(input.AcquisitionValue),
		"other_costs":        round2(input.OtherCosts),
		"held_by":            heldBy,
		"portfolio_id":       portfolioID,
		"current_value":      round2(current),
		"valuation_date":     valuationDate,
		"valuer":             strings.TrimSpace(input.Valuer),
		"next_valuation":     nextValuation,
		"updated_at":         time.Now(),
	}
	if err := DB.Model(&models.Property{}).Where("id = ?", property.ID).Updates(updates).Error; err != nil {
		return nil, err
	}

	updated, err := getProperty(property.ID)
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleProperty, "Edited property", updated.Reference+" "+updated.Name,
		before+" → "+fmt.Sprintf("%s at %s, acquired at %s, valued at %s",
			updated.Type, updated.Location, plainAmount(updated.AcquisitionValue), plainAmount(updated.CurrentValue)))
	return updated, nil
}

func getProperty(propertyID string) (*models.Property, error) {
	var property models.Property
	if err := DB.Where("id = ?", propertyID).First(&property).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Property not found")
		}
		return nil, err
	}
	normalisePropertyDates(&property)
	return &property, nil
}

func normalisePropertyDates(property *models.Property) {
	for _, date := range []**string{&property.AcquisitionDate, &property.ValuationDate, &property.NextValuation} {
		if *date != nil {
			trimmed := normaliseDate(**date)
			*date = &trimmed
		}
	}
}

func propertyNameLookup() (map[string]string, error) {
	var properties []models.Property
	if err := DB.Find(&properties).Error; err != nil {
		return nil, err
	}
	names := make(map[string]string, len(properties))
	for _, property := range properties {
		names[property.ID] = property.Name
	}
	return names, nil
}

/* ---- Tenants ---- */

// TenantRow is a tenant with how many leases it holds, so the register
// shows who is under contract and who is only on file.
type TenantRow struct {
	models.Tenant
	Leases       int64 `json:"leases"`
	ActiveLeases int64 `json:"active_leases"`
}

func ListTenants() ([]TenantRow, error) {
	var tenants []models.Tenant
	if err := DB.Order("name").Find(&tenants).Error; err != nil {
		return nil, err
	}
	leases, err := loadLeases()
	if err != nil {
		return nil, err
	}

	now := time.Now()
	total := make(map[string]int64)
	active := make(map[string]int64)
	for _, lease := range leases {
		total[lease.TenantID]++
		if leaseStatus(lease.StartDate, lease.EndDate, now) == LeaseActive {
			active[lease.TenantID]++
		}
	}

	rows := make([]TenantRow, 0, len(tenants))
	for _, tenant := range tenants {
		rows = append(rows, TenantRow{
			Tenant:       tenant,
			Leases:       total[tenant.ID],
			ActiveLeases: active[tenant.ID],
		})
	}
	return rows, nil
}

type CreateTenantInput struct {
	Name         string `json:"name"`
	ContactName  string `json:"contact_name"`
	ContactEmail string `json:"contact_email"`
	ContactPhone string `json:"contact_phone"`
	Notes        string `json:"notes"`
}

func CreateTenant(actor *models.User, input CreateTenantInput) (*models.Tenant, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, BadRequest("Tenant name is required")
	}
	if len(name) > 200 {
		return nil, BadRequest("Tenant name must be 200 characters or fewer")
	}

	var clash models.Tenant
	err := DB.Where("lower(name) = lower(?)", name).First(&clash).Error
	if err == nil {
		return nil, Conflict("A tenant named " + clash.Name + " already exists")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	tenant := models.Tenant{
		ID:           uuid.NewString(),
		Name:         name,
		ContactName:  strings.TrimSpace(input.ContactName),
		ContactEmail: NormalizeEmail(input.ContactEmail),
		ContactPhone: strings.TrimSpace(input.ContactPhone),
		Notes:        strings.TrimSpace(input.Notes),
		CreatedBy:    actor.ID,
		CreatedAt:    time.Now(),
	}
	if err := DB.Create(&tenant).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleProperty, "Added tenant", tenant.Name, "")
	return &tenant, nil
}

func getTenant(tenantID string) (*models.Tenant, error) {
	var tenant models.Tenant
	if err := DB.Where("id = ?", tenantID).First(&tenant).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Tenant not found")
		}
		return nil, err
	}
	return &tenant, nil
}

func tenantNameLookup() (map[string]string, error) {
	var tenants []models.Tenant
	if err := DB.Find(&tenants).Error; err != nil {
		return nil, err
	}
	names := make(map[string]string, len(tenants))
	for _, tenant := range tenants {
		names[tenant.ID] = tenant.Name
	}
	return names, nil
}

/* ---- Leases ---- */

// LeaseRow is a lease with the names it refers to, the rent each bill
// carries and where it stands today.
type LeaseRow struct {
	models.Lease
	PropertyName  string  `json:"property_name"`
	TenantName    string  `json:"tenant_name"`
	RentPerPeriod float64 `json:"rent_per_period"`
	Status        string  `json:"status"`
	// Set when the lease's area exceeds what the property has vacant — a
	// visible warning rather than a block, per the spec.
	Warning string `json:"warning,omitempty"`
}

func ListLeases() ([]LeaseRow, error) {
	leases, err := loadLeases()
	if err != nil {
		return nil, err
	}
	propertyNames, err := propertyNameLookup()
	if err != nil {
		return nil, err
	}
	tenantNames, err := tenantNameLookup()
	if err != nil {
		return nil, err
	}

	now := time.Now()
	rows := make([]LeaseRow, 0, len(leases))
	for _, lease := range leases {
		rows = append(rows, decorateLease(lease, propertyNames[lease.PropertyID], tenantNames[lease.TenantID], now))
	}
	return rows, nil
}

func decorateLease(lease models.Lease, propertyName, tenantName string, now time.Time) LeaseRow {
	return LeaseRow{
		Lease:         lease,
		PropertyName:  propertyName,
		TenantName:    tenantName,
		RentPerPeriod: rentPerPeriod(lease.AnnualRent, lease.Frequency),
		Status:        leaseStatus(lease.StartDate, lease.EndDate, now),
	}
}

// loadLeases returns every lease, newest start first, with its dates trimmed
// to the plain form the status check compares.
func loadLeases() ([]models.Lease, error) {
	var leases []models.Lease
	if err := DB.Order("start_date DESC, created_at DESC").Find(&leases).Error; err != nil {
		return nil, err
	}
	for i := range leases {
		leases[i].StartDate = normaliseDate(leases[i].StartDate)
		leases[i].EndDate = normaliseDate(leases[i].EndDate)
	}
	return leases, nil
}

type CreateLeaseInput struct {
	PropertyID string `json:"property_id"`
	// The tenant, either picked off the register by id or typed by name. A
	// name not already on the register is added to it.
	TenantID   string `json:"tenant_id"`
	TenantName string `json:"tenant_name"`
	StartDate  string `json:"start_date"`
	EndDate    string `json:"end_date"`
	// Either may be given with the start date; whichever is blank is
	// computed from the other two, per the spec. Given both, the term wins
	// and the end date is recomputed from it.
	TermMonths int `json:"term_months"`
	// Derived from the area and rate where those are given, since the rent
	// a lease bills is area by rate and a second figure kept beside it is a
	// figure that will eventually disagree. Supply it only for a lease
	// captured on a flat rent with no area or rate behind it.
	AnnualRent float64 `json:"annual_rent"`
	Frequency  string  `json:"frequency"`

	// The commercial terms a rent schedule is worked out from. All
	// optional: a lease that states none bills its flat AnnualRent on its
	// Frequency, exactly as before. See services/rent_schedule.go.
	AreaSqft           float64 `json:"area_sqft"`
	RentRatePerSqft    float64 `json:"rent_rate_per_sqft"`
	ServiceRatePerSqft float64 `json:"service_rate_per_sqft"`
	RateBasis          string  `json:"rate_basis"`
	EscalationPct      float64 `json:"escalation_pct"`
	EscalateService    bool    `json:"escalate_service"`
	ClientSharePct     float64 `json:"client_share_pct"`
	ShareChanges       string  `json:"share_changes"`
	RateChanges        string  `json:"rate_changes"`

	// Where the rent is received. The custodian comes off the register, by
	// id or by name; the account is that custodian's own.
	RentCustodianID string `json:"rent_custodian_id"`
	RentCustodian   string `json:"rent_custodian"`
	RentAccount     string `json:"rent_account"`
}

// resolveLeaseTenant finds the tenant a lease names — by id where the form
// picked one off the register, by name where it was typed. A name not on
// the register is added to it: a lease is how most tenants first arrive,
// and making the desk register one separately beforehand only invites the
// same party being entered twice under two spellings.
func resolveLeaseTenant(actor *models.User, tenantID, name string) (*models.Tenant, error) {
	if trimmed := strings.TrimSpace(tenantID); trimmed != "" {
		return getTenant(trimmed)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, BadRequest("The tenant is required")
	}

	var existing models.Tenant
	err := DB.Where("lower(name) = lower(?)", name).First(&existing).Error
	if err == nil {
		return &existing, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	return CreateTenant(actor, CreateTenantInput{Name: name})
}

func CreateLease(actor *models.User, input CreateLeaseInput) (*LeaseRow, error) {
	property, err := getProperty(strings.TrimSpace(input.PropertyID))
	if err != nil {
		return nil, err
	}
	tenant, err := resolveLeaseTenant(actor, input.TenantID, input.TenantName)
	if err != nil {
		return nil, err
	}

	start := strings.TrimSpace(input.StartDate)
	end := strings.TrimSpace(input.EndDate)
	if start == "" {
		return nil, BadRequest("The lease start date is required")
	}
	if _, err := time.Parse(dateLayout, start); err != nil {
		return nil, BadRequest("Dates must be formatted YYYY-MM-DD")
	}

	// The end date and the term are kept in step: given a term, the end
	// date is computed from it; given only an end date, the term is read
	// back off it.
	termMonths := input.TermMonths
	switch {
	case termMonths > 0:
		end, err = leaseEndFromTerm(start, termMonths)
		if err != nil {
			return nil, BadRequest("The lease start date is not a date a term can run from")
		}
	case end != "":
		if _, err := time.Parse(dateLayout, end); err != nil {
			return nil, BadRequest("Dates must be formatted YYYY-MM-DD")
		}
		if end < start {
			return nil, BadRequest("The lease cannot end before it starts")
		}
		termMonths, err = leaseTermFromDates(start, end)
		if err != nil {
			return nil, BadRequest("These dates could not be read as a term")
		}
	default:
		return nil, BadRequest("Either the lease's end date or its term in months is required")
	}
	frequency := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(input.Frequency), "-", "_"))
	if frequency == "" {
		frequency = models.RentQuarterly
	}
	if _, ok := periodsPerYear[frequency]; !ok {
		return nil, BadRequest("Rent frequency must be MONTHLY, QUARTERLY, SEMI_ANNUAL or ANNUAL")
	}

	rateBasis := strings.ToUpper(strings.TrimSpace(input.RateBasis))
	switch rateBasis {
	case models.RateBasisQuarterly, models.RateBasisAnnual:
		// kept as given
	default:
		rateBasis = models.RateBasisMonthly
	}
	if input.ClientSharePct < 0 || input.ClientSharePct > 100 {
		return nil, BadRequest("The client's share of rent must be between 0 and 100 per cent")
	}
	if input.AreaSqft < 0 || input.RentRatePerSqft < 0 || input.ServiceRatePerSqft < 0 {
		return nil, BadRequest("Area and rates cannot be negative")
	}

	// The rent a lease bills is area by rate, so the annual figure is worked
	// out from the terms rather than typed beside them — two figures for one
	// amount is two figures that will eventually disagree. A lease captured
	// on a flat rent with no area or rate behind it states its own.
	annualRent := round2(input.AnnualRent)
	if annualRent <= 0 {
		terms := rentScheduleTermsFor(models.Lease{
			AreaSqft:        input.AreaSqft,
			RentRatePerSqft: input.RentRatePerSqft,
			RateBasis:       rateBasis,
			Frequency:       frequency,
		})
		annualRent = round2(terms.AreaSqft * terms.MonthlyRentRate * 12)
	}
	if annualRent <= 0 {
		return nil, BadRequest(
			"Capture the leasable area and the rent rate per square foot, or an annual rent for a lease that has neither")
	}

	// Rent is received into a custodian account, and the custodian is the
	// register's own so a receipt can be matched against the statement it
	// sends. See resolveCustodian.
	custodian, err := resolveCustodian(input.RentCustodianID, input.RentCustodian)
	if err != nil {
		return nil, err
	}

	lease := models.Lease{
		ID:         uuid.NewString(),
		PropertyID: property.ID,
		TenantID:   tenant.ID,
		StartDate:  start,
		EndDate:    end,
		TermMonths: termMonths,
		AnnualRent: annualRent,
		Frequency:  frequency,
		CreatedBy:  actor.ID,
		CreatedAt:  time.Now(),

		// The schedule terms, where the lease was captured with them. Left
		// at zero the lease simply bills its flat annual rent, as before.
		AreaSqft:           input.AreaSqft,
		RentRatePerSqft:    input.RentRatePerSqft,
		ServiceRatePerSqft: input.ServiceRatePerSqft,
		RateBasis:          rateBasis,
		EscalationPct:      input.EscalationPct,
		EscalateService:    input.EscalateService,
		ClientSharePct:     input.ClientSharePct,
		ShareChanges:       strings.TrimSpace(input.ShareChanges),
		RateChanges:        strings.TrimSpace(input.RateChanges),
		RentAccount:        strings.TrimSpace(input.RentAccount),
	}
	if custodian != nil {
		lease.RentCustodianID = &custodian.ID
		lease.RentCustodian = custodian.Name
	}
	if err := DB.Create(&lease).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleProperty, "Added lease", property.Name,
		tenant.Name+" "+start+" to "+end+", "+plainAmount(lease.AnnualRent)+" a year "+strings.ToLower(frequency))

	row := decorateLease(lease, property.Name, tenant.Name, time.Now())
	// A lease exceeding the property's vacant area is still saved — the
	// spec leaves the hard-stop question open — but is flagged so the desk
	// sees it rather than finding out later.
	if input.AreaSqft > 0 && property.LettableAreaSqft > 0 {
		leases, err := loadLeases()
		if err == nil {
			occupied := occupiedAreaOn(leases, property.ID, lease.ID, time.Now())
			vacant, _ := occupancyFor(property.LettableAreaSqft, occupied)
			if input.AreaSqft > vacant {
				row.Warning = fmt.Sprintf(
					"This lease's %.0f sqft exceeds the %.0f sqft left vacant on %s.",
					input.AreaSqft, vacant, property.Name)
			}
		}
	}
	return &row, nil
}

func getLease(leaseID string) (*models.Lease, error) {
	var lease models.Lease
	if err := DB.Where("id = ?", leaseID).First(&lease).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Lease not found")
		}
		return nil, err
	}
	lease.StartDate = normaliseDate(lease.StartDate)
	lease.EndDate = normaliseDate(lease.EndDate)
	return &lease, nil
}

// loadLeaseRow re-reads one lease with its property and tenant names, for
// the handlers below that return the row after changing it.
func loadLeaseRow(leaseID string) (*LeaseRow, error) {
	lease, err := getLease(leaseID)
	if err != nil {
		return nil, err
	}
	property, err := getProperty(lease.PropertyID)
	if err != nil {
		return nil, err
	}
	tenant, err := getTenant(lease.TenantID)
	if err != nil {
		return nil, err
	}
	row := decorateLease(*lease, property.Name, tenant.Name, time.Now())
	return &row, nil
}

/* ---- Lease renegotiation — dated share and price changes ----
   The same pattern a facility's split uses (see UpdatePrivateFinancingSplit):
   a change names the month it takes effect from, is merged into whatever the
   lease already holds rather than replacing the whole list, and a second
   change naming a month already changed corrects it rather than layering
   over it. Earlier months are never restated — see shareAtMonth. */

type LeaseShareChangeInput struct {
	EffectiveFrom  string  `json:"effective_from"`
	ClientSharePct float64 `json:"client_share_pct"`
}

// AddLeaseShareChange renegotiates the client's share of rent & parking
// from the named month on.
func AddLeaseShareChange(actor *models.User, leaseID string, input LeaseShareChangeInput) (*LeaseRow, error) {
	lease, err := getLease(leaseID)
	if err != nil {
		return nil, err
	}
	if input.ClientSharePct < 0 || input.ClientSharePct > 100 {
		return nil, BadRequest("The client's share must be between 0 and 100 per cent")
	}
	month, err := resolveShareChangeMonth(input.EffectiveFrom)
	if err != nil {
		return nil, err
	}

	existing := parseShareChanges(lease.ShareChanges)
	changes := make([]PrivateFinancingShareChange, 0, len(existing)+1)
	for _, change := range existing {
		if change.EffectiveFrom != month {
			changes = append(changes, change)
		}
	}
	changes = append(changes, PrivateFinancingShareChange{
		EffectiveFrom:  month,
		ClientSharePct: input.ClientSharePct,
		FirmSharePct:   round2(100 - input.ClientSharePct),
	})
	sort.SliceStable(changes, func(i, j int) bool { return changes[i].EffectiveFrom < changes[j].EffectiveFrom })

	if err := DB.Model(&models.Lease{}).Where("id = ?", lease.ID).
		Update("share_changes", encodeShareChanges(changes)).Error; err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModuleProperty, "Renegotiated lease rent share", lease.ID,
		fmt.Sprintf("client %.0f%% from %s", input.ClientSharePct, month))
	return loadLeaseRow(leaseID)
}

// RemoveLeaseShareChange drops one dated change, leaving the base share (or
// whatever change precedes it) to stand in its place.
func RemoveLeaseShareChange(actor *models.User, leaseID, month string) (*LeaseRow, error) {
	lease, err := getLease(leaseID)
	if err != nil {
		return nil, err
	}
	month = strings.TrimSpace(month)
	changes := make([]PrivateFinancingShareChange, 0)
	for _, change := range parseShareChanges(lease.ShareChanges) {
		if change.EffectiveFrom != month {
			changes = append(changes, change)
		}
	}
	if err := DB.Model(&models.Lease{}).Where("id = ?", lease.ID).
		Update("share_changes", encodeShareChanges(changes)).Error; err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModuleProperty, "Removed lease rent-share change", lease.ID, month)
	return loadLeaseRow(leaseID)
}

// UpdateLeaseBaseShareInput sets the share in force before any dated change
// — the figure a lease captured with none at all bills its whole term on.
type UpdateLeaseBaseShareInput struct {
	ClientSharePct float64 `json:"client_share_pct"`
}

func UpdateLeaseBaseShare(actor *models.User, leaseID string, input UpdateLeaseBaseShareInput) (*LeaseRow, error) {
	if input.ClientSharePct < 0 || input.ClientSharePct > 100 {
		return nil, BadRequest("The client's share must be between 0 and 100 per cent")
	}
	lease, err := getLease(leaseID)
	if err != nil {
		return nil, err
	}
	if err := DB.Model(&models.Lease{}).Where("id = ?", lease.ID).
		Update("client_share_pct", input.ClientSharePct).Error; err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModuleProperty, "Set base lease rent share", lease.ID,
		fmt.Sprintf("client %.0f%%", input.ClientSharePct))
	return loadLeaseRow(leaseID)
}

type LeaseRateChangeInput struct {
	EffectiveFrom string  `json:"effective_from"`
	RatePerSqft   float64 `json:"rate_per_sqft"`
}

// AddLeaseRateChange renegotiates the rent & parking rate per square foot
// from the named month on — escalation then continues from this rate at
// the next anniversary, per the spec.
func AddLeaseRateChange(actor *models.User, leaseID string, input LeaseRateChangeInput) (*LeaseRow, error) {
	lease, err := getLease(leaseID)
	if err != nil {
		return nil, err
	}
	if input.RatePerSqft < 0 {
		return nil, BadRequest("The rate cannot be negative")
	}
	month, err := resolveShareChangeMonth(input.EffectiveFrom)
	if err != nil {
		return nil, err
	}

	existing := parseRateChanges(lease.RateChanges)
	changes := make([]RentRateChange, 0, len(existing)+1)
	for _, change := range existing {
		if change.EffectiveFrom != month {
			changes = append(changes, change)
		}
	}
	changes = append(changes, RentRateChange{EffectiveFrom: month, RatePerSqft: input.RatePerSqft})
	sortByEffectiveFrom(changes)

	if err := DB.Model(&models.Lease{}).Where("id = ?", lease.ID).
		Update("rate_changes", encodeRateChanges(changes)).Error; err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModuleProperty, "Changed lease rent rate", lease.ID,
		fmt.Sprintf("%s/sqft from %s", plainAmount(input.RatePerSqft), month))
	return loadLeaseRow(leaseID)
}

func RemoveLeaseRateChange(actor *models.User, leaseID, month string) (*LeaseRow, error) {
	lease, err := getLease(leaseID)
	if err != nil {
		return nil, err
	}
	month = strings.TrimSpace(month)
	changes := make([]RentRateChange, 0)
	for _, change := range parseRateChanges(lease.RateChanges) {
		if change.EffectiveFrom != month {
			changes = append(changes, change)
		}
	}
	if err := DB.Model(&models.Lease{}).Where("id = ?", lease.ID).
		Update("rate_changes", encodeRateChanges(changes)).Error; err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModuleProperty, "Removed lease rent-rate change", lease.ID, month)
	return loadLeaseRow(leaseID)
}

/* ---- Rent collection ---- */

// RentInvoiceRow is a receivable raised under a lease, with the names the
// rent screen shows and the balance still owed.
type RentInvoiceRow struct {
	models.Invoice
	PropertyName string  `json:"property_name"`
	TenantName   string  `json:"tenant_name"`
	Outstanding  float64 `json:"outstanding"`
	// Past its due date with a balance owing.
	Overdue bool `json:"overdue"`
}

func ListRentInvoices() ([]RentInvoiceRow, error) {
	invoices, err := loadRentInvoices()
	if err != nil {
		return nil, err
	}
	propertyNames, err := propertyNameLookup()
	if err != nil {
		return nil, err
	}

	today := time.Now().Format(dateLayout)
	rows := make([]RentInvoiceRow, 0, len(invoices))
	for _, invoice := range invoices {
		rows = append(rows, decorateRentInvoice(invoice, propertyNames, today))
	}
	return rows, nil
}

func decorateRentInvoice(invoice models.Invoice, propertyNames map[string]string, today string) RentInvoiceRow {
	row := RentInvoiceRow{
		Invoice:     invoice,
		TenantName:  invoice.Customer,
		Outstanding: round2(invoice.Amount - invoice.Paid),
	}
	if invoice.PropertyID != nil {
		row.PropertyName = propertyNames[*invoice.PropertyID]
	}
	row.Overdue = row.Outstanding > 0 && invoice.DueDate != "" && invoice.DueDate < today
	return row
}

// loadRentInvoices returns every invoice raised under a lease, newest first.
func loadRentInvoices() ([]models.Invoice, error) {
	var invoices []models.Invoice
	if err := DB.Where("lease_id IS NOT NULL").
		Order("issue_date DESC, created_at DESC").Find(&invoices).Error; err != nil {
		return nil, err
	}
	for i := range invoices {
		invoices[i].IssueDate = normaliseDate(invoices[i].IssueDate)
		invoices[i].DueDate = normaliseDate(invoices[i].DueDate)
	}
	return invoices, nil
}

type CreateRentInvoiceInput struct {
	LeaseID string `json:"lease_id"`
	// The period billed, e.g. "2026-09" or "Q3 2026".
	Period string `json:"period"`
	// Defaults to the lease's rent per period.
	Amount      float64 `json:"amount"`
	IssueDate   string  `json:"issue_date"`
	DueDate     string  `json:"due_date"`
	Description string  `json:"description"`

	// Set when the invoice is raised from a rent schedule row rather than
	// typed by hand: the untaxed lines it was built from, the tax on them,
	// and how the rent and parking line split between the client and
	// SIBK — kept on the invoice itself rather than re-derived later. Amount
	// is still the figure actually posted (rent + service + tax); these are
	// only its breakdown.
	RentAmount    float64 `json:"rent_amount"`
	ServiceAmount float64 `json:"service_amount"`
	TaxAmount     float64 `json:"tax_amount"`
	ClientShare   float64 `json:"client_share"`
	SIBKShare     float64 `json:"sibk_share"`
}

// CreateRentInvoice raises the receivable for one rent period: Dr Accounts
// Receivable, Cr Rental Income, through the same posting every invoice uses.
func CreateRentInvoice(actor *models.User, input CreateRentInvoiceInput) (*RentInvoiceRow, error) {
	lease, err := getLease(strings.TrimSpace(input.LeaseID))
	if err != nil {
		return nil, err
	}
	property, err := getProperty(lease.PropertyID)
	if err != nil {
		return nil, err
	}
	tenant, err := getTenant(lease.TenantID)
	if err != nil {
		return nil, err
	}

	period := strings.TrimSpace(input.Period)
	if period == "" {
		return nil, BadRequest("The rent period is required")
	}
	if len(period) > 40 {
		return nil, BadRequest("The period must be 40 characters or fewer")
	}
	amount := input.Amount
	if amount == 0 {
		amount = rentPerPeriod(lease.AnnualRent, lease.Frequency)
	}
	if amount <= 0 {
		return nil, BadRequest("The rent amount must be greater than zero")
	}

	description := strings.TrimSpace(input.Description)
	if description == "" {
		description = "Rent for " + period + " — " + property.Name
	}

	invoice, err := CreateInvoice(actor, CreateInvoiceInput{
		Customer:      tenant.Name,
		LeaseID:       lease.ID,
		PropertyID:    property.ID,
		Period:        period,
		Kind:          "Rent",
		IssueDate:     input.IssueDate,
		DueDate:       input.DueDate,
		IncomeAccount: AccRentalIncome,
		Amount:        amount,
		Description:   description,
		RentAmount:    round2(input.RentAmount),
		ServiceAmount: round2(input.ServiceAmount),
		TaxAmount:     round2(input.TaxAmount),
		ClientShare:   round2(input.ClientShare),
		SIBKShare:     round2(input.SIBKShare),
	})
	if err != nil {
		return nil, err
	}

	row := decorateRentInvoice(*invoice, map[string]string{property.ID: property.Name}, time.Now().Format(dateLayout))
	return &row, nil
}

// ReceiveRentPayment applies money to a rent invoice. It refuses an invoice
// that is not rent so the property screen cannot settle a management fee by
// mistake; the accounting hub is where every other receivable is paid.
func ReceiveRentPayment(actor *models.User, invoiceID string, input PaymentInput) (*RentInvoiceRow, error) {
	var existing models.Invoice
	if err := DB.Where("id = ?", invoiceID).First(&existing).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Rent invoice not found")
		}
		return nil, err
	}
	if existing.LeaseID == nil {
		return nil, BadRequest("This invoice is not a rent invoice; receive it under Accounting")
	}

	invoice, err := ReceiveInvoicePayment(actor, invoiceID, input)
	if err != nil {
		return nil, err
	}
	invoice.IssueDate = normaliseDate(invoice.IssueDate)
	invoice.DueDate = normaliseDate(invoice.DueDate)

	propertyNames, err := propertyNameLookup()
	if err != nil {
		return nil, err
	}
	row := decorateRentInvoice(*invoice, propertyNames, time.Now().Format(dateLayout))
	return &row, nil
}

/* ---- Expenses ---- */

// PropertyExpenseRow is a payable entered against a property.
type PropertyExpenseRow struct {
	models.Bill
	PropertyName string  `json:"property_name"`
	Outstanding  float64 `json:"outstanding"`
}

func ListPropertyExpenses() ([]PropertyExpenseRow, error) {
	bills, err := loadPropertyBills()
	if err != nil {
		return nil, err
	}
	propertyNames, err := propertyNameLookup()
	if err != nil {
		return nil, err
	}

	rows := make([]PropertyExpenseRow, 0, len(bills))
	for _, bill := range bills {
		rows = append(rows, decorateExpense(bill, propertyNames))
	}
	return rows, nil
}

func decorateExpense(bill models.Bill, propertyNames map[string]string) PropertyExpenseRow {
	row := PropertyExpenseRow{Bill: bill, Outstanding: round2(bill.Amount - bill.Paid)}
	if bill.PropertyID != nil {
		row.PropertyName = propertyNames[*bill.PropertyID]
	}
	return row
}

func loadPropertyBills() ([]models.Bill, error) {
	var bills []models.Bill
	if err := DB.Where("property_id IS NOT NULL").
		Order("issue_date DESC, created_at DESC").Find(&bills).Error; err != nil {
		return nil, err
	}
	for i := range bills {
		bills[i].IssueDate = normaliseDate(bills[i].IssueDate)
		bills[i].DueDate = normaliseDate(bills[i].DueDate)
	}
	return bills, nil
}

type CreatePropertyExpenseInput struct {
	PropertyID  string  `json:"property_id"`
	Date        string  `json:"date"`
	Category    string  `json:"category"`
	Supplier    string  `json:"supplier"`
	Description string  `json:"description"`
	Amount      float64 `json:"amount"`
	DueDate     string  `json:"due_date"`
}

// CreatePropertyExpense enters a property cost as a bill: Dr Property
// Expenses, Cr Accounts Payable. Paying it is done where every bill is paid,
// under Accounting.
func CreatePropertyExpense(actor *models.User, input CreatePropertyExpenseInput) (*PropertyExpenseRow, error) {
	property, err := getProperty(strings.TrimSpace(input.PropertyID))
	if err != nil {
		return nil, err
	}
	category := strings.TrimSpace(input.Category)
	if category == "" {
		return nil, BadRequest("An expense category is required")
	}
	supplier := strings.TrimSpace(input.Supplier)
	if supplier == "" {
		return nil, BadRequest("The supplier or payee is required")
	}

	bill, err := CreateBill(actor, CreateBillInput{
		Supplier:       supplier,
		Category:       category,
		PropertyID:     property.ID,
		IssueDate:      input.Date,
		DueDate:        input.DueDate,
		ExpenseAccount: AccPropertyExpenses,
		Amount:         input.Amount,
		Description:    strings.TrimSpace(input.Description),
	})
	if err != nil {
		return nil, err
	}

	row := decorateExpense(*bill, map[string]string{property.ID: property.Name})
	return &row, nil
}

/* ---- Valuations ---- */

// ValuationRow is one revaluation with the property's name and the change
// it recorded.
type ValuationRow struct {
	models.PropertyValuation
	PropertyName string `json:"property_name"`
	// Change from the previous value, as a percentage; nil when there was no
	// previous value to move from.
	VariancePercent *float64 `json:"variance_percent"`
}

func ListValuations() ([]ValuationRow, error) {
	var valuations []models.PropertyValuation
	if err := DB.Order("valuation_date DESC, created_at DESC").Find(&valuations).Error; err != nil {
		return nil, err
	}
	propertyNames, err := propertyNameLookup()
	if err != nil {
		return nil, err
	}

	rows := make([]ValuationRow, 0, len(valuations))
	for _, valuation := range valuations {
		rows = append(rows, decorateValuation(valuation, propertyNames[valuation.PropertyID]))
	}
	return rows, nil
}

func decorateValuation(valuation models.PropertyValuation, propertyName string) ValuationRow {
	valuation.ValuationDate = normaliseDate(valuation.ValuationDate)
	if valuation.NextValuation != nil {
		trimmed := normaliseDate(*valuation.NextValuation)
		valuation.NextValuation = &trimmed
	}
	row := ValuationRow{PropertyValuation: valuation, PropertyName: propertyName}
	if valuation.PreviousValue > 0 {
		variance := round2((valuation.CurrentValue - valuation.PreviousValue) / valuation.PreviousValue * 100)
		row.VariancePercent = &variance
	}
	return row
}

type CreateValuationInput struct {
	PropertyID    string  `json:"property_id"`
	ValuationDate string  `json:"valuation_date"`
	Valuer        string  `json:"valuer"`
	CurrentValue  float64 `json:"current_value"`
	NextValuation string  `json:"next_valuation"`
}

// RecordValuation writes the valuation and moves the property to the new
// value in one transaction, so the register and the history never disagree.
func RecordValuation(actor *models.User, input CreateValuationInput) (*ValuationRow, error) {
	property, err := getProperty(strings.TrimSpace(input.PropertyID))
	if err != nil {
		return nil, err
	}
	date, err := requiredDate(input.ValuationDate)
	if err != nil {
		return nil, err
	}
	if input.CurrentValue <= 0 {
		return nil, BadRequest("The valuation must be greater than zero")
	}
	nextValuation, err := optionalDate(input.NextValuation)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	valuation := models.PropertyValuation{
		ID:            uuid.NewString(),
		PropertyID:    property.ID,
		ValuationDate: date,
		Valuer:        strings.TrimSpace(input.Valuer),
		PreviousValue: property.CurrentValue,
		CurrentValue:  round2(input.CurrentValue),
		NextValuation: nextValuation,
		CreatedBy:     actor.ID,
		CreatedAt:     now,
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&valuation).Error; err != nil {
			return err
		}
		return tx.Model(&models.Property{}).Where("id = ?", property.ID).Updates(map[string]any{
			"current_value":  valuation.CurrentValue,
			"next_valuation": nextValuation,
			"updated_at":     now,
		}).Error
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleProperty, "Recorded valuation", property.Name,
		plainAmount(valuation.PreviousValue)+" to "+plainAmount(valuation.CurrentValue)+" by "+valuation.Valuer)
	row := decorateValuation(valuation, property.Name)
	return &row, nil
}

/* ---- Documents ---- */

// Document lifecycle, read off the expiry date.
const (
	DocumentCurrent = "CURRENT"
	DocumentExpired = "EXPIRED"
)

// PropertyDocumentRow is a filed document with the property it belongs to
// and whether it is still current.
type PropertyDocumentRow struct {
	models.Document
	PropertyName string `json:"property_name"`
	Status       string `json:"status"`
}

// ListAllPropertyDocuments returns every property's paperwork, newest first,
// for the register view across the whole portfolio.
func ListAllPropertyDocuments() ([]PropertyDocumentRow, error) {
	var documents []models.Document
	if err := DB.Where("owner_type = ?", models.DocumentOwnerProperty).
		Order("created_at DESC").Find(&documents).Error; err != nil {
		return nil, err
	}
	propertyNames, err := propertyNameLookup()
	if err != nil {
		return nil, err
	}

	today := time.Now().Format(dateLayout)
	rows := make([]PropertyDocumentRow, 0, len(documents))
	for _, document := range documents {
		normaliseDocumentDates(&document)
		status := DocumentCurrent
		if document.ExpiresAt != nil && *document.ExpiresAt < today {
			status = DocumentExpired
		}
		rows = append(rows, PropertyDocumentRow{
			Document:     document,
			PropertyName: propertyNames[document.OwnerID],
			Status:       status,
		})
	}
	return rows, nil
}
