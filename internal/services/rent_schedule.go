package services

// One lease's rent over its whole term: what the tenant is invoiced each
// quarter, and how the rent inside it divides between the client and the
// firm.
//
// A lease is not a loan, and the differences all show up here:
//
//   - Rent is struck on area by rate, not on a principal. Both the rent and
//     the service charge are so many dollars a square foot, quoted per month
//     or per quarter, and the invoice is the area times the rate.
//   - It is billed a quarter in advance, so the schedule's unit is the
//     quarterly invoice, not the month.
//   - It escalates. On each lease anniversary the rate goes up by a stated
//     percentage — the rent always, the service charge only where the lease
//     says so.
//   - Only the rent is shared. The service charge reimburses a cost: it is
//     billed to the tenant and kept whole, never split with the client.
//
// The arithmetic:
//
//	rent and parking  = area x rent rate x (3 if the rate is monthly else 1)
//	service charge    = area x service rate x the same multiplier
//	net invoice       = rent and parking + service charge
//	client share      = the quarter's three months each taken at the share in
//	                    force that month, summed
//
// The split is applied a month at a time rather than a quarter at a time
// because a renegotiation bites at a month boundary, and a quarter billed in
// advance can straddle one. An invoice spanning a change therefore carries
// both percentages — the schedule reports them as "30 -> 80" — and the money
// is divided correctly even though the invoice is a single document. Earlier
// months are never restated.

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
)

// DefaultLeaseClientSharePct is the client's share of rent where the lease
// states none — the same weighting a facility uses, the firm taking the
// larger part for managing the asset.
const DefaultLeaseClientSharePct = 30.0

// DefaultSalesTaxPct is charged on the untaxed amount of every bill — rent
// and parking and the service charge alike — per the sample bill. Per
// section 11 of the spec this rate, and whether it reaches the service
// charge too, is still to be confirmed with the finance team; until then
// every lease bills at this one rate.
const DefaultSalesTaxPct = 16.0

// maxLeasePeriods caps how far a schedule will expand, the same guard the
// other schedules carry against a term captured centuries out.
const maxLeasePeriods = 480

/* ---- Terms ---- */

// RentScheduleTerms are the terms one lease's schedule was worked out under.
type RentScheduleTerms struct {
	AreaSqft           float64 `json:"area_sqft"`
	RentRatePerSqft    float64 `json:"rent_rate_per_sqft"`
	ServiceRatePerSqft float64 `json:"service_rate_per_sqft"`
	RateBasis          string  `json:"rate_basis"`
	// The rent and service rates above, normalised to a monthly figure — a
	// per-year rate divided by 12, a per-quarter rate (kept for leases
	// captured before the spec settled on month/year) divided by 3.
	MonthlyRentRate    float64 `json:"monthly_rent_rate"`
	MonthlyServiceRate float64 `json:"monthly_service_rate"`
	// How a bill is raised: monthly, quarterly, semi-annual or annual — the
	// lease's own Frequency. MonthsPerInvoice is how many months one bill
	// covers (1/3/6/12); InvoicesPerYear is how many bills a year that is,
	// which is also where each lease anniversary falls.
	Frequency        string  `json:"frequency"`
	MonthsPerInvoice int     `json:"months_per_invoice"`
	InvoicesPerYear  int     `json:"invoices_per_year"`
	SalesTaxPct      float64 `json:"sales_tax_pct"`
	EscalationPct    float64 `json:"escalation_pct"`
	EscalateService  bool    `json:"escalate_service"`
	ClientSharePct   float64 `json:"client_share_pct"`
	FirmSharePct     float64 `json:"firm_share_pct"`
	// How long the lease runs, and how many invoices that is.
	Years    float64 `json:"years"`
	Invoices int     `json:"invoices"`

	ShareChanges []PrivateFinancingShareChange `json:"share_changes,omitempty"`
	RateChanges  []RentRateChange              `json:"rate_changes,omitempty"`
}

// RentRateChange is a renegotiation of the rent rate itself, effective from
// the first quarterly invoice dated on or after the month it names.
type RentRateChange struct {
	EffectiveFrom string  `json:"effective_from"`
	RatePerSqft   float64 `json:"rate_per_sqft"`
}

// encodeRateChanges renders changes back into the one string the lease
// stores them in — the mirror of parseRateChanges.
func encodeRateChanges(changes []RentRateChange) string {
	clauses := make([]string, 0, len(changes))
	for _, change := range changes {
		clauses = append(clauses, fmt.Sprintf("%s=%s",
			change.EffectiveFrom, strconv.FormatFloat(change.RatePerSqft, 'f', -1, 64)))
	}
	return strings.Join(clauses, ";")
}

// parseRateChanges reads "2026-08=1.25;2027-01=1.40". A clause that does not
// name a month and a positive rate is dropped rather than guessed at.
func parseRateChanges(raw string) []RentRateChange {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	changes := make([]RentRateChange, 0, 4)
	for _, clause := range strings.FieldsFunc(raw, func(r rune) bool { return r == ';' || r == ',' }) {
		month, rate, ok := strings.Cut(clause, "=")
		if !ok {
			continue
		}
		month = strings.TrimSpace(month)
		if _, err := time.Parse("2006-01", month); err != nil {
			continue
		}
		value, err := strconv.ParseFloat(strings.TrimSpace(rate), 64)
		if err != nil || value < 0 {
			continue
		}
		changes = append(changes, RentRateChange{EffectiveFrom: month, RatePerSqft: value})
	}
	sortByEffectiveFrom(changes)
	return changes
}

func sortByEffectiveFrom(changes []RentRateChange) {
	for i := 1; i < len(changes); i++ {
		for j := i; j > 0 && changes[j].EffectiveFrom < changes[j-1].EffectiveFrom; j-- {
			changes[j], changes[j-1] = changes[j-1], changes[j]
		}
	}
}

// rentScheduleTermsFor reads what the lease states, filling in the firm's
// defaults where it is silent.
func rentScheduleTermsFor(lease models.Lease) RentScheduleTerms {
	terms := RentScheduleTerms{
		AreaSqft:           lease.AreaSqft,
		RentRatePerSqft:    lease.RentRatePerSqft,
		ServiceRatePerSqft: lease.ServiceRatePerSqft,
		RateBasis:          strings.ToUpper(strings.TrimSpace(lease.RateBasis)),
		SalesTaxPct:        DefaultSalesTaxPct,
		EscalationPct:      lease.EscalationPct,
		EscalateService:    lease.EscalateService,
		ClientSharePct:     lease.ClientSharePct,
		ShareChanges:       parseShareChanges(lease.ShareChanges),
		RateChanges:        parseRateChanges(lease.RateChanges),
	}

	// The rate quoted per year is divided by 12; per quarter (kept only for
	// leases captured before the spec settled on month/year) by 3. Anything
	// else, including the default, is read as already monthly.
	monthlyDivisor := 1.0
	switch terms.RateBasis {
	case models.RateBasisAnnual:
		monthlyDivisor = 12
	case models.RateBasisQuarterly:
		monthlyDivisor = 3
	default:
		terms.RateBasis = models.RateBasisMonthly
	}
	terms.MonthlyRentRate = terms.RentRatePerSqft / monthlyDivisor
	terms.MonthlyServiceRate = terms.ServiceRatePerSqft / monthlyDivisor

	terms.Frequency = strings.ToUpper(strings.TrimSpace(lease.Frequency))
	invoicesPerYear, known := periodsPerYear[terms.Frequency]
	if !known {
		terms.Frequency = models.RentQuarterly
		invoicesPerYear = periodsPerYear[models.RentQuarterly]
	}
	terms.InvoicesPerYear = invoicesPerYear
	terms.MonthsPerInvoice = 12 / invoicesPerYear

	if terms.ClientSharePct <= 0 {
		terms.ClientSharePct = DefaultLeaseClientSharePct
	}
	terms.FirmSharePct = round2(100 - terms.ClientSharePct)
	return terms
}

// shareAtMonth is the client's share of rent in force in the given month,
// the base moved on by every change effective that month or earlier.
func (terms RentScheduleTerms) shareAtMonth(month string) float64 {
	share := terms.ClientSharePct
	for _, change := range terms.ShareChanges {
		if change.EffectiveFrom <= month {
			share = change.ClientSharePct
		}
	}
	return share
}

/* ---- The schedule ---- */

// RentMonth is one month inside a quarterly invoice — the unit the split is
// actually applied on.
type RentMonth struct {
	// YYYY-MM, and "Aug 2026".
	Period string `json:"period"`
	Label  string `json:"label"`
	// Which invoice this month is billed on, and which lease year it falls in.
	InvoiceNumber int `json:"invoice_number"`
	LeaseYear     int `json:"lease_year"`

	Rent          float64 `json:"rent"`
	ServiceCharge float64 `json:"service_charge"`
	// Rent and parking plus service charge, before tax.
	Net float64 `json:"net"`

	ClientSharePct float64 `json:"client_share_pct"`
	FirmSharePct   float64 `json:"firm_share_pct"`
	ClientShare    float64 `json:"client_share"`
	FirmShare      float64 `json:"firm_share"`
}

// RentInvoiceSchedule is one quarterly invoice: the quarter billed in
// advance, and the three months inside it.
type RentInvoiceSchedule struct {
	Number int `json:"number"`
	// "Jan 2026 – Mar 2026", and the first month as YYYY-MM.
	Label     string `json:"label"`
	Period    string `json:"period"`
	LeaseYear int    `json:"lease_year"`
	// The rent rate this invoice was struck at, after escalations and any
	// rate change in force.
	RatePerSqft float64 `json:"rate_per_sqft"`

	Rent          float64 `json:"rent"`
	ServiceCharge float64 `json:"service_charge"`
	// Rent and parking plus service charge, before tax.
	Net float64 `json:"net"`
	// Sales tax on the untaxed amount, and the amount including it — the
	// figure the bill's own total is raised for. Sharing is always worked
	// out on the untaxed rent and parking; tax is never shared.
	SalesTax float64 `json:"sales_tax"`
	Total    float64 `json:"total"`

	ClientShare float64 `json:"client_share"`
	FirmShare   float64 `json:"firm_share"`
	// Every distinct split the invoice's months were divided on — two where
	// the quarter straddles a renegotiation.
	ClientSharePcts []float64 `json:"client_share_pcts"`

	Months []RentMonth `json:"months"`
	// True once the quarter has started, so a screen can tell what has been
	// billed from what is still to come.
	Due bool `json:"due"`
}

// RentSchedule is one lease's whole term.
type RentSchedule struct {
	LeaseID      string `json:"lease_id"`
	PropertyID   string `json:"property_id"`
	PropertyName string `json:"property_name"`
	TenantID     string `json:"tenant_id"`
	TenantName   string `json:"tenant_name"`
	StartDate    string `json:"start_date"`
	EndDate      string `json:"end_date"`
	AsOf         string `json:"as_of"`

	Terms    RentScheduleTerms     `json:"terms"`
	Invoices []RentInvoiceSchedule `json:"invoices"`
	Months   []RentMonth           `json:"months"`

	// The whole term.
	TotalRent          float64 `json:"total_rent"`
	TotalServiceCharge float64 `json:"total_service_charge"`
	TotalNet           float64 `json:"total_net"`
	TotalSalesTax      float64 `json:"total_sales_tax"`
	TotalGross         float64 `json:"total_gross"`
	TotalClientShare   float64 `json:"total_client_share"`
	TotalFirmShare     float64 `json:"total_firm_share"`
	// What the first invoice comes to, which is the figure a lease is
	// usually quoted and checked on.
	FirstInvoiceNet float64 `json:"first_invoice_net"`
}

// monthKey is a month index back to "2006-01", counting months from year 0.
func monthKey(index int) string {
	return fmt.Sprintf("%04d-%02d", index/12, index%12+1)
}

func monthIndex(period string) (int, bool) {
	parsed, err := time.Parse("2006-01", period)
	if err != nil {
		return 0, false
	}
	return parsed.Year()*12 + int(parsed.Month()) - 1, true
}

func monthLabel(index int) string {
	return fmt.Sprintf("%s %d", monthNames[index%12], index/12)
}

// buildRentSchedule expands one lease's term into bills raised at its own
// billing frequency — monthly, quarterly, semi-annual or annual. Kept free
// of the database so the arithmetic can be checked on its own.
//
// Escalation lands on each lease anniversary — the first bill of every
// lease year, since every frequency divides 12 evenly — and a captured rate
// change overrides the escalated rate from the first bill dated on or after
// the month it names.
func buildRentSchedule(startMonth int, periods int, asOfMonth int,
	terms RentScheduleTerms) ([]RentInvoiceSchedule, []RentMonth) {

	monthsPerInvoice := terms.MonthsPerInvoice
	if monthsPerInvoice <= 0 {
		monthsPerInvoice = 3
	}
	invoicesPerYear := terms.InvoicesPerYear
	if invoicesPerYear <= 0 {
		invoicesPerYear = 12 / monthsPerInvoice
	}
	if periods <= 0 || periods > maxLeasePeriods || terms.AreaSqft <= 0 {
		return []RentInvoiceSchedule{}, []RentMonth{}
	}

	multiplier := float64(monthsPerInvoice)
	rentRate, serviceRate := terms.MonthlyRentRate, terms.MonthlyServiceRate
	if rentRate == 0 && serviceRate == 0 {
		// A lease captured before rates were normalised to monthly: fall
		// back to the raw rate as quoted, treated as already monthly.
		rentRate, serviceRate = terms.RentRatePerSqft, terms.ServiceRatePerSqft
	}
	taxRate := terms.SalesTaxPct
	if taxRate <= 0 {
		taxRate = DefaultSalesTaxPct
	}

	invoices := make([]RentInvoiceSchedule, 0, periods)
	months := make([]RentMonth, 0, periods*monthsPerInvoice)

	for q := 0; q < periods; q++ {
		start := startMonth + monthsPerInvoice*q

		// Each anniversary — the first bill of every lease year — puts the
		// rate up. The service charge follows only where the lease says so.
		if q > 0 && q%invoicesPerYear == 0 {
			rentRate = rentRate * (1 + terms.EscalationPct/100)
			if terms.EscalateService {
				serviceRate = serviceRate * (1 + terms.EscalationPct/100)
			}
		}
		// A captured rate change replaces the escalated rate from the first
		// bill dated on or after its month.
		for _, change := range terms.RateChanges {
			if at, ok := monthIndex(change.EffectiveFrom); ok && at <= start && (q == 0 || at > start-monthsPerInvoice) {
				rentRate = change.RatePerSqft
			}
		}

		rent := round2(terms.AreaSqft * rentRate * multiplier)
		service := round2(terms.AreaSqft * serviceRate * multiplier)
		untaxed := round2(rent + service)
		tax := round2(untaxed * taxRate / 100)

		invoice := RentInvoiceSchedule{
			Number:        q + 1,
			Label:         monthLabel(start) + " – " + monthLabel(start+monthsPerInvoice-1),
			Period:        monthKey(start),
			LeaseYear:     q/invoicesPerYear + 1,
			RatePerSqft:   rentRate,
			Rent:          rent,
			ServiceCharge: service,
			Net:           untaxed,
			SalesTax:      tax,
			Total:         round2(untaxed + tax),
			Due:           start <= asOfMonth,
			Months:        make([]RentMonth, 0, monthsPerInvoice),
		}

		// The period split into its months, so a share change that lands
		// mid-period divides the money correctly. The last month absorbs
		// the rounding, so the months always add back to the bill exactly.
		var rentSoFar, serviceSoFar float64
		for m := 0; m < monthsPerInvoice; m++ {
			monthRent, monthService := round2(rent/multiplier), round2(service/multiplier)
			if m == monthsPerInvoice-1 {
				monthRent, monthService = round2(rent-rentSoFar), round2(service-serviceSoFar)
			}
			rentSoFar, serviceSoFar = round2(rentSoFar+monthRent), round2(serviceSoFar+monthService)

			period := monthKey(start + m)
			clientPct := terms.shareAtMonth(period)
			// Only the rent is shared. The service charge reimburses a cost.
			clientShare := round2(monthRent * clientPct / 100)

			month := RentMonth{
				Period:         period,
				Label:          monthLabel(start + m),
				InvoiceNumber:  q + 1,
				LeaseYear:      q/invoicesPerYear + 1,
				Rent:           monthRent,
				ServiceCharge:  monthService,
				Net:            round2(monthRent + monthService),
				ClientSharePct: clientPct,
				FirmSharePct:   round2(100 - clientPct),
				ClientShare:    clientShare,
				FirmShare:      round2(monthRent - clientShare),
			}
			invoice.Months = append(invoice.Months, month)
			months = append(months, month)

			invoice.ClientShare = round2(invoice.ClientShare + month.ClientShare)
			invoice.FirmShare = round2(invoice.FirmShare + month.FirmShare)
			if !containsFloat(invoice.ClientSharePcts, clientPct) {
				invoice.ClientSharePcts = append(invoice.ClientSharePcts, clientPct)
			}
		}
		invoices = append(invoices, invoice)
	}
	return invoices, months
}

/* ---- Loading one lease's schedule ---- */

// RentScheduleFor is one lease's rent schedule over its whole term.
//
// salesTax, given, overrides the default rate the schedule is taxed at —
// the desk's own workbench figure, per section 11 of the spec ("sales tax
// rate... to be confirmed"), checked against the lease's own total rather
// than stored against it: changing it here previews the bills differently
// without renegotiating anything.
//
// A lease that states no area or rate has no schedule to run: it is billed
// on its flat annual rent instead, which is how leases were captured before
// these terms existed, and the caller is told so rather than handed an
// empty table.
func RentScheduleFor(leaseID, asOf string, salesTax *float64) (*RentSchedule, error) {
	var lease models.Lease
	if err := DB.Where("id = ?", leaseID).First(&lease).Error; err != nil {
		return nil, NotFound("Lease not found")
	}
	at, err := resolveAsOf(asOf)
	if err != nil {
		return nil, err
	}

	terms := rentScheduleTermsFor(lease)
	if salesTax != nil {
		if *salesTax < 0 || *salesTax > 100 {
			return nil, BadRequest("Sales tax must be between 0 and 100 per cent")
		}
		terms.SalesTaxPct = *salesTax
	}
	if terms.AreaSqft <= 0 || terms.RentRatePerSqft <= 0 {
		return nil, BadRequest(
			"This lease carries no lettable area and rate, so there is no rent schedule to run. Capture them against the lease first.")
	}

	start, err := time.Parse(dateLayout, normaliseDate(lease.StartDate))
	if err != nil {
		return nil, BadRequest("This lease's start date is not a date a schedule can run from")
	}
	end, err := time.Parse(dateLayout, normaliseDate(lease.EndDate))
	if err != nil {
		return nil, BadRequest("This lease's end date is not a date a schedule can run to")
	}
	if !end.After(start) {
		return nil, BadRequest("This lease ends before it starts, so it has no term to schedule")
	}

	startMonth := start.Year()*12 + int(start.Month()) - 1
	endMonth := end.Year()*12 + int(end.Month()) - 1
	// Whole billing periods, rounded up: a term ending part way through one
	// is still billed that period, since rent is taken in advance.
	periods := (endMonth-startMonth)/terms.MonthsPerInvoice + 1
	terms.Invoices = periods
	terms.Years = round2(float64(periods) / float64(terms.InvoicesPerYear))

	asOfMonth := at.Year()*12 + int(at.Month()) - 1
	invoices, months := buildRentSchedule(startMonth, periods, asOfMonth, terms)

	schedule := &RentSchedule{
		LeaseID:    lease.ID,
		PropertyID: lease.PropertyID,
		TenantID:   lease.TenantID,
		StartDate:  normaliseDate(lease.StartDate),
		EndDate:    normaliseDate(lease.EndDate),
		AsOf:       at.Format(dateLayout),
		Terms:      terms,
		Invoices:   invoices,
		Months:     months,
	}
	for _, invoice := range invoices {
		schedule.TotalRent = round2(schedule.TotalRent + invoice.Rent)
		schedule.TotalServiceCharge = round2(schedule.TotalServiceCharge + invoice.ServiceCharge)
		schedule.TotalNet = round2(schedule.TotalNet + invoice.Net)
		schedule.TotalSalesTax = round2(schedule.TotalSalesTax + invoice.SalesTax)
		schedule.TotalGross = round2(schedule.TotalGross + invoice.Total)
		schedule.TotalClientShare = round2(schedule.TotalClientShare + invoice.ClientShare)
		schedule.TotalFirmShare = round2(schedule.TotalFirmShare + invoice.FirmShare)
	}
	if len(invoices) > 0 {
		schedule.FirstInvoiceNet = invoices[0].Net
	}

	var property models.Property
	if DB.Where("id = ?", lease.PropertyID).First(&property).Error == nil {
		schedule.PropertyName = property.Name
	}
	var tenant models.Tenant
	if DB.Where("id = ?", lease.TenantID).First(&tenant).Error == nil {
		schedule.TenantName = tenant.Name
	}
	return schedule, nil
}
