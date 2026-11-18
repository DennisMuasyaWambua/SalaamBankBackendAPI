package models

import "time"

/* ---- Governance registers ----------------------------------------------
   Two registers the Capital Markets Authority requires a market intermediary
   to keep, and which nothing else in this system stood in for:

   - Complaints (Conduct of Business Regs 2011, reg 16): a procedure and a
     register, the complainant updated at least every three months, and any
     complaint still unresolved after three months reported to the CMA within
     24 hours.
   - Conflicts of interest (reg 12): conflicts identified, documented and
     disclosed.

   Both are kept the way the rest of this system keeps a record: nothing is
   deleted, a closure needs a stated outcome, and whoever raised an entry is
   not the person who signs it off. */

// How a complaint reached the firm. Recorded because reg 16 counts from
// receipt, and a letter received on Friday is not the same as a call taken
// on Monday.
const (
	ComplaintChannelEmail     = "EMAIL"
	ComplaintChannelPhone     = "PHONE"
	ComplaintChannelLetter    = "LETTER"
	ComplaintChannelInPerson  = "IN_PERSON"
	ComplaintChannelRegulator = "REGULATOR" // referred on by the CMA itself
	ComplaintChannelOther     = "OTHER"
)

const (
	ComplaintCategoryService      = "SERVICE"
	ComplaintCategoryFees         = "FEES"
	ComplaintCategoryPerformance  = "PERFORMANCE"
	ComplaintCategoryStatement    = "STATEMENT"
	ComplaintCategoryUnauthorised = "UNAUTHORISED_TRANSACTION"
	ComplaintCategoryDataPrivacy  = "DATA_PRIVACY"
	ComplaintCategoryMisselling   = "MISSELLING"
	ComplaintCategoryStaffConduct = "STAFF_CONDUCT"
	ComplaintCategoryOther        = "OTHER"
)

// A complaint's life. AWAITING_COMPLAINANT stops the three-monthly update
// clock from counting time the firm is not the one holding the work, but it
// does not stop the escalation clock: the regulator counts from receipt
// however the file is sitting.
const (
	ComplaintOpen          = "OPEN"
	ComplaintInvestigating = "INVESTIGATING"
	ComplaintAwaiting      = "AWAITING_COMPLAINANT"
	ComplaintResolved      = "RESOLVED"
	ComplaintClosed        = "CLOSED"
	ComplaintWithdrawn     = "WITHDRAWN"
)

const (
	ComplaintSeverityLow      = "LOW"
	ComplaintSeverityMedium   = "MEDIUM"
	ComplaintSeverityHigh     = "HIGH"
	ComplaintSeverityMaterial = "MATERIAL" // reg 27 notifiable in its own right
)

// Complaint is one complainant's grievance, from receipt to a closure the
// complainant has been told about.
type Complaint struct {
	ID string `gorm:"type:char(36);primaryKey" json:"id"`
	// What the register calls it out loud — "CMP000014" — assigned once, in
	// the order complaints are actually received.
	Reference string `gorm:"size:20;uniqueIndex" json:"reference"`

	// A complainant need not be a client on the books: a prospect turned away
	// at onboarding, or a beneficiary of a scheme, can complain too. So the
	// name is always recorded and the client link is optional.
	ClientID         *string `gorm:"type:char(36);index" json:"client_id"`
	ClientName       string  `gorm:"size:200" json:"client_name"`
	ComplainantName  string  `gorm:"size:200;not null" json:"complainant_name"`
	ComplainantEmail string  `gorm:"size:255" json:"complainant_email"`
	ComplainantPhone string  `gorm:"size:50" json:"complainant_phone"`

	// What it is about, where it points, and how bad it is.
	Channel     string  `gorm:"size:20;not null" json:"channel"`
	Category    string  `gorm:"size:30;not null" json:"category"`
	Severity    string  `gorm:"size:12;not null;default:'MEDIUM';index" json:"severity"`
	Summary     string  `gorm:"type:text;not null" json:"summary"`
	PortfolioID *string `gorm:"type:char(36);index" json:"portfolio_id"`
	// The transaction or order complained of, where there is one — an
	// unauthorised-transaction complaint is about a specific entry.
	TransactionID *string `gorm:"type:char(36);index" json:"transaction_id"`
	OrderID       *string `gorm:"type:char(36);index" json:"order_id"`

	// Dates are stored as date strings for the same reason as everywhere else
	// in this schema: the column is a date, and Go's zero time lands in year 1.
	ReceivedOn     string  `gorm:"type:date;not null;index" json:"received_on"`
	AcknowledgedOn *string `gorm:"type:date" json:"acknowledged_on"`

	// Who is answerable for it. A complaint with no owner is how a complaint
	// goes quiet, so one is required from the moment it is logged.
	OwnerUserID int64  `gorm:"not null;index" json:"owner_user_id"`
	OwnerName   string `gorm:"size:160" json:"owner_name"`

	Status string `gorm:"size:24;not null;default:'OPEN';index" json:"status"`

	// When the complainant is next owed an update. Set on logging and moved
	// forward by each update that actually went to them — see
	// services/complaints.go.
	NextUpdateDue *string `gorm:"type:date;index" json:"next_update_due"`

	// The outcome, and the date it was put to the complainant. Reg 16 is not
	// satisfied by an internally resolved file: a complaint cannot be closed
	// until the outcome has gone out, which is what OutcomeSentOn evidences.
	Outcome       string  `gorm:"type:text" json:"outcome"`
	OutcomeSentOn *string `gorm:"type:date" json:"outcome_sent_on"`
	ResolvedOn    *string `gorm:"type:date" json:"resolved_on"`

	ClosedByUserID *int64     `json:"closed_by_user_id"`
	ClosedAt       *time.Time `json:"closed_at"`

	// Reg 16: unresolved after three months, reported to the CMA within 24
	// hours. EscalationDueAt is when that 24 hours runs out; it is set by the
	// sweep the moment the complaint becomes reportable, so a desk can see
	// the deadline rather than work it out.
	EscalationDueAt   *time.Time `json:"escalation_due_at"`
	EscalatedAt       *time.Time `json:"escalated_at"`
	EscalatedByUserID *int64     `json:"escalated_by_user_id"`
	EscalationNote    string     `gorm:"type:text" json:"escalation_note"`
	// Reg 27 notification, where the complaint is itself a material event
	// rather than merely a slow one.
	NotifiableBreach bool `gorm:"not null;default:false" json:"notifiable_breach"`

	CreatedByUserID int64     `json:"created_by_user_id"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`

	Updates []ComplaintUpdate `gorm:"foreignKey:ComplaintID" json:"updates,omitempty"`
}

// What one entry on a complaint's history is. Only an update actually sent to
// the complainant resets the three-monthly clock, which is why the kind is
// recorded rather than inferred from the note.
const (
	ComplaintUpdateProgress   = "PROGRESS"
	ComplaintUpdateContact    = "COMPLAINANT_CONTACT"
	ComplaintUpdateInternal   = "INTERNAL_NOTE"
	ComplaintUpdateOutcome    = "OUTCOME"
	ComplaintUpdateEscalation = "ESCALATION"
	ComplaintUpdateStatus     = "STATUS_CHANGE"
)

// ComplaintUpdate is one entry on the file, append-only. A correction is a
// further entry saying so, never an edit of what was written before.
type ComplaintUpdate struct {
	ID          string `gorm:"type:char(36);primaryKey" json:"id"`
	ComplaintID string `gorm:"type:char(36);not null;index" json:"complaint_id"`
	UpdateType  string `gorm:"size:24;not null" json:"update_type"`
	Note        string `gorm:"type:text;not null" json:"note"`
	// Whether this update went to the complainant, and on what date. An
	// internal note has neither, and does not satisfy reg 16.
	SentToComplainant bool    `gorm:"not null;default:false" json:"sent_to_complainant"`
	SentOn            *string `gorm:"type:date" json:"sent_on"`
	Channel           string  `gorm:"size:20" json:"channel"`

	RecordedByUserID int64     `gorm:"not null" json:"recorded_by_user_id"`
	RecordedByName   string    `gorm:"size:160" json:"recorded_by_name"`
	CreatedAt        time.Time `gorm:"index" json:"created_at"`
}

/* ---- Conflicts of interest (reg 12) ----------------------------------- */

const (
	ConflictCategoryRelatedParty = "RELATED_PARTY"
	ConflictCategoryPersonal     = "PERSONAL_INTEREST"
	ConflictCategoryGift         = "GIFT_HOSPITALITY"
	ConflictCategoryOutsideBiz   = "OUTSIDE_BUSINESS"
	ConflictCategoryCrossClient  = "CROSS_CLIENT"
	ConflictCategoryRemuneration = "REMUNERATION"
	ConflictCategoryDirectorship = "DIRECTORSHIP"
	ConflictCategoryOther        = "OTHER"
)

const (
	ConflictPartyStaff          = "STAFF"
	ConflictPartyDirector       = "DIRECTOR"
	ConflictPartyClient         = "CLIENT"
	ConflictPartyCounterparty   = "COUNTERPARTY"
	ConflictPartyRelatedCompany = "RELATED_COMPANY"
)

// A conflict's life: identified, then managed, then disclosed to whoever it
// affects, then closed when it no longer exists. Disclosure is a state of its
// own because reg 12 asks for three separate things — identification,
// management and disclosure — and a register that collapsed them could not
// show which had actually happened.
const (
	ConflictIdentified = "IDENTIFIED"
	ConflictMitigated  = "MITIGATED"
	ConflictDisclosed  = "DISCLOSED"
	ConflictClosed     = "CLOSED"
)

const (
	ConflictSeverityLow      = "LOW"
	ConflictSeverityMedium   = "MEDIUM"
	ConflictSeverityHigh     = "HIGH"
	ConflictSeverityMaterial = "MATERIAL"
)

// ConflictOfInterest is one entry on the register: what the conflict is, who
// it runs between, how it is managed, and who has been told.
type ConflictOfInterest struct {
	ID        string `gorm:"type:char(36);primaryKey" json:"id"`
	Reference string `gorm:"size:20;uniqueIndex" json:"reference"`

	Title       string `gorm:"size:240;not null" json:"title"`
	Description string `gorm:"type:text;not null" json:"description"`
	Category    string `gorm:"size:24;not null" json:"category"`
	Severity    string `gorm:"size:12;not null;default:'MEDIUM';index" json:"severity"`

	// Who the conflict is with. A staff conflict names the user, so the
	// register can be read per person at a review; everything else names the
	// party as text because it is outside the system.
	PartyType   string  `gorm:"size:20;not null" json:"party_type"`
	PartyName   string  `gorm:"size:200;not null" json:"party_name"`
	StaffUserID *int64  `gorm:"index" json:"staff_user_id"`
	ClientID    *string `gorm:"type:char(36);index" json:"client_id"`
	// The investment or relationship it touches, where it touches one.
	PortfolioID  *string `gorm:"type:char(36);index" json:"portfolio_id"`
	Counterparty string  `gorm:"size:200" json:"counterparty"`

	IdentifiedOn       string `gorm:"type:date;not null;index" json:"identified_on"`
	IdentifiedByUserID int64  `gorm:"not null" json:"identified_by_user_id"`
	IdentifiedByName   string `gorm:"size:160" json:"identified_by_name"`

	Status string `gorm:"size:16;not null;default:'IDENTIFIED';index" json:"status"`

	// How it is managed — the second of reg 12's three requirements. A
	// conflict cannot leave IDENTIFIED without this being stated.
	MitigationMeasure string  `gorm:"type:text" json:"mitigation_measure"`
	MitigatedOn       *string `gorm:"type:date" json:"mitigated_on"`

	// The third: who was told, when, and how.
	DisclosedTo      string  `gorm:"size:240" json:"disclosed_to"`
	DisclosedOn      *string `gorm:"type:date" json:"disclosed_on"`
	DisclosureMethod string  `gorm:"size:40" json:"disclosure_method"`
	DisclosureNote   string  `gorm:"type:text" json:"disclosure_note"`

	// Reviewed by someone other than whoever identified it — the same
	// separation the rest of this system applies to any judgement that could
	// be made to suit the person making it.
	ReviewedByUserID *int64     `json:"reviewed_by_user_id"`
	ReviewedByName   string     `gorm:"size:160" json:"reviewed_by_name"`
	ReviewedAt       *time.Time `json:"reviewed_at"`
	ReviewNote       string     `gorm:"type:text" json:"review_note"`
	// When the entry is next due a look. A conflict that is managed rather
	// than removed does not stay managed on its own.
	ReviewDue *string `gorm:"type:date;index" json:"review_due"`

	ClosedOn       *string `gorm:"type:date" json:"closed_on"`
	ClosureNote    string  `gorm:"type:text" json:"closure_note"`
	ClosedByUserID *int64  `json:"closed_by_user_id"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}
