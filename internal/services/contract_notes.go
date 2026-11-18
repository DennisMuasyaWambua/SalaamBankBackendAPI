package services

// Contract notes, and the settlements they carry.
//
// Conduct of Business reg 14: a contract note confirms an executed trade to
// the client, and must not be issued later than the end of the next trading
// day. That is the hardest deadline in the regulations this system answers
// to, and until now there was nothing in the codebase to meet it — no note,
// no deadline, no delivery log (docs/GAP_ANALYSIS.md §3.6).
//
// Two things make this more than a table.
//
// The deadline is a calendar question, not arithmetic. "The next trading
// day" after a Friday trade is Monday; after a gazetted holiday it is
// whatever the calendar says, and Kenyan holidays are gazetted at a few
// days' notice. So the due date comes from LoadCalendar().NextBusinessDay
// rather than from adding one to a date.
//
// And the settlement date is the same question again with a different
// answer: SettlementDateFor walks the asset class's own cycle over the same
// calendar. A note therefore carries both — the deadline it must be issued
// by, and the day the money actually moves — which is what makes it the
// back office's settlement record as well as the client's confirmation.

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

/* ---- Raising notes from trades ------------------------------------------ */

// ContractNoteGenerationResult is what one generation run came to.
type ContractNoteGenerationResult struct {
	AsOf    string `json:"as_of"`
	Raised  int    `json:"raised"`
	Skipped int    `json:"skipped"`
	// Orders that could not have a note raised, and why — an order with no
	// trade date has no deadline to count from, and saying so is better
	// than leaving a trade silently unconfirmed.
	Unraisable []ContractNoteUnraisable `json:"unraisable,omitempty"`
}

// ContractNoteUnraisable is one trade that cannot be confirmed yet.
type ContractNoteUnraisable struct {
	OrderID     string `json:"order_id"`
	OrderNumber string `json:"order_number"`
	Reason      string `json:"reason"`
}

// GenerateContractNotes raises a note for every approved trade that has not
// got one.
//
// Safe to run as often as is useful: one note per order is enforced by a
// unique index as well as by the check here, because a client reading a
// second confirmation of the same trade would reasonably take it for a
// second trade.
func GenerateContractNotes(actor *models.User, asOf string) (*ContractNoteGenerationResult, error) {
	when := strings.TrimSpace(asOf)
	if when == "" {
		when = time.Now().Format(dateLayout)
	}
	when, err := requiredDate(when)
	if err != nil {
		return nil, err
	}

	var orders []models.Order
	if err := DB.Where("status = ?", OrderApproved).Order("created_at").Find(&orders).Error; err != nil {
		return nil, err
	}

	existing := map[string]bool{}
	var notes []models.ContractNote
	if err := DB.Select("order_id").Find(&notes).Error; err != nil {
		return nil, err
	}
	for _, note := range notes {
		existing[note.OrderID] = true
	}

	portfolios, err := portfolioClientLookup()
	if err != nil {
		return nil, err
	}

	result := &ContractNoteGenerationResult{AsOf: when, Unraisable: []ContractNoteUnraisable{}}
	for _, order := range orders {
		if existing[order.ID] {
			result.Skipped++
			continue
		}
		tradeDate := ""
		if order.PlacementDate != nil {
			tradeDate = normaliseDate(*order.PlacementDate)
		}
		if tradeDate == "" {
			result.Unraisable = append(result.Unraisable, ContractNoteUnraisable{
				OrderID: order.ID, OrderNumber: order.OrderNumber,
				Reason: "no trade date on the order, so reg 14's next-trading-day deadline cannot be counted from anything",
			})
			continue
		}

		if err := raiseContractNote(order, tradeDate, portfolios[order.PortfolioID]); err != nil {
			return nil, err
		}
		result.Raised++
	}

	if actor != nil {
		RecordAudit(actor, AuditModuleOrders, "Generated contract notes", when,
			fmt.Sprintf("%d note(s) raised, %d trade(s) already confirmed", result.Raised, result.Skipped))
	}
	return result, nil
}

// raiseContractNote writes one note, with both of its dates worked out on
// the business calendar.
func raiseContractNote(order models.Order, tradeDate, clientID string) error {
	trade, err := time.Parse(dateLayout, tradeDate)
	if err != nil {
		return BadRequest("The trade date on " + order.OrderNumber + " is not a date")
	}

	dueDate, err := nextTradingDay(trade)
	if err != nil {
		return err
	}
	settlementDate, assumed := settlementFor(order.AssetClass, trade)

	now := time.Now()
	return DB.Transaction(func(tx *gorm.DB) error {
		reference, err := nextContractNoteReference(tx)
		if err != nil {
			return err
		}
		return tx.Create(&models.ContractNote{
			ID: uuid.NewString(), Reference: reference,
			OrderID: order.ID, OrderNumber: order.OrderNumber,
			PortfolioID: order.PortfolioID, ClientID: clientID,
			InstrumentID: order.InstrumentID, AssetClass: order.AssetClass,
			Side: order.Side, Amount: order.Amount, Currency: order.Currency,
			PriceRate: order.PriceRate, Counterparty: order.Counterparty,
			TradeDate: tradeDate, DueDate: dueDate,
			SettlementDate: settlementDate, SettlementAssumed: assumed,
			Status:    models.ContractNoteDraft,
			CreatedAt: now, UpdatedAt: now,
		}).Error
	})
}

// nextTradingDay is reg 14's deadline: the first business day after the
// trade, on the Kenyan calendar — not the trade date plus one.
func nextTradingDay(trade time.Time) (string, error) {
	calendar, err := LoadCalendar(CalendarKenya)
	if err != nil {
		return "", err
	}
	return calendar.NextBusinessDay(trade).Format(dateLayout), nil
}

// settlementFor is when the money actually moves, from the asset class's own
// cycle. The order carries the class's display name while the settlement
// register is keyed by its code, so the register is asked for the code first.
//
// A class with no rule on file settles same-day and says so — see
// SettlementCycle.Assumed, which is carried onto the note rather than
// presented as a date somebody checked.
func settlementFor(assetClassName string, trade time.Time) (string, bool) {
	code := assetClassCodeFor(assetClassName)
	if code == "" {
		return "", true
	}
	cycle, err := SettlementDateFor(code, models.MarketOTC, trade)
	if err != nil || cycle == nil {
		return "", true
	}
	return cycle.SettlementDate, cycle.Assumed
}

// assetClassCodeFor looks a class's code up by the name an order carries.
// Blank where the universe has no such class — a free-text class on an old
// order, which has no settlement cycle to find.
func assetClassCodeFor(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	var assetClass models.AssetClass
	if err := DB.Where("lower(name) = lower(?)", name).First(&assetClass).Error; err != nil {
		return ""
	}
	return assetClass.Code
}

func nextContractNoteReference(tx *gorm.DB) (string, error) {
	var next int64
	if err := tx.Raw(`SELECT nextval('contract_note_reference_seq')`).Scan(&next).Error; err != nil {
		return "", err
	}
	return fmt.Sprintf("CN%06d", next), nil
}

// portfolioClientLookup is each portfolio's owning client, for stamping onto a
// note: a confirmation goes to a client, not to a portfolio.
func portfolioClientLookup() (map[string]string, error) {
	var rows []struct {
		ID       string `gorm:"column:id"`
		ClientID string `gorm:"column:client_id"`
	}
	if err := DB.Model(&models.Portfolio{}).Select("id, client_id").Scan(&rows).Error; err != nil {
		return nil, err
	}
	clients := make(map[string]string, len(rows))
	for _, row := range rows {
		clients[row.ID] = row.ClientID
	}
	return clients, nil
}

/* ---- Issuing and delivering --------------------------------------------- */

// IssueContractNote marks a note as issued to the client. This is the act
// reg 14 puts a deadline on, so it records who did it and when, and the
// calendar decides afterwards whether it was late — never the person doing
// it.
func IssueContractNote(actor *models.User, id string) (*models.ContractNote, error) {
	note, err := getContractNote(id)
	if err != nil {
		return nil, err
	}
	if note.Status != models.ContractNoteDraft {
		return nil, Conflict("This contract note has already been issued")
	}

	now := time.Now()
	actorID := actor.ID
	if err := DB.Model(&models.ContractNote{}).Where("id = ?", note.ID).
		Updates(map[string]any{
			"status": models.ContractNoteIssued, "issued_at": now,
			"issued_by_user_id": actorID, "updated_at": now,
		}).Error; err != nil {
		return nil, err
	}

	detail := "On time"
	if now.Format(dateLayout) > note.DueDate {
		detail = "Late — due " + note.DueDate + " under Conduct of Business reg 14"
	}
	RecordAudit(actor, AuditModuleOrders, "Issued a contract note",
		note.Reference+" "+note.OrderNumber, detail)
	return getContractNote(note.ID)
}

// RecordContractNoteDeliveryInput is the evidence reg 14 asks be logged:
// how the note reached the client, where it went, and when.
type RecordContractNoteDeliveryInput struct {
	Method      string `json:"method"`
	DeliveredOn string `json:"delivered_on"`
	To          string `json:"to"`
	Reference   string `json:"reference"`
	Note        string `json:"note"`
	// Set where delivery was attempted and did not arrive — a bounced
	// address, a returned letter. A failure is logged, not hidden: a note
	// that never reached the client is the thing the log exists to surface.
	Failed bool `json:"failed"`
}

var contractNoteDeliveryMethods = []string{
	models.ContractNoteDeliveryEmail, models.ContractNoteDeliveryPortal,
	models.ContractNoteDeliveryPost, models.ContractNoteDeliveryHand,
}

// RecordContractNoteDelivery logs that a note reached the client, or did
// not. Issuing has to have happened first: there is nothing to deliver
// until the note exists as something sent.
func RecordContractNoteDelivery(actor *models.User, id string,
	input RecordContractNoteDeliveryInput) (*models.ContractNote, error) {

	note, err := getContractNote(id)
	if err != nil {
		return nil, err
	}
	if note.Status == models.ContractNoteDraft {
		return nil, Conflict("Issue this contract note before logging its delivery")
	}
	method := strings.ToUpper(strings.TrimSpace(input.Method))
	if !isOneOf(method, contractNoteDeliveryMethods) {
		return nil, BadRequest("Delivery method must be one of " +
			strings.Join(contractNoteDeliveryMethods, ", "))
	}
	deliveredOn, err := requiredDate(input.DeliveredOn)
	if err != nil {
		return nil, err
	}
	deliveredAt, err := time.Parse(dateLayout, deliveredOn)
	if err != nil {
		return nil, BadRequest("delivered_on must be a date formatted YYYY-MM-DD")
	}

	status := models.ContractNoteDelivered
	if input.Failed {
		status = models.ContractNoteFailed
	}
	actorID := actor.ID
	if err := DB.Model(&models.ContractNote{}).Where("id = ?", note.ID).
		Updates(map[string]any{
			"status": status, "delivered_at": deliveredAt,
			"delivered_by_user_id": actorID, "delivery_method": method,
			"delivery_to":        strings.TrimSpace(input.To),
			"delivery_reference": strings.TrimSpace(input.Reference),
			"delivery_note":      strings.TrimSpace(input.Note),
			"updated_at":         time.Now(),
		}).Error; err != nil {
		return nil, err
	}

	outcome := "Delivered by " + method + " on " + deliveredOn
	if input.Failed {
		outcome = "Delivery failed by " + method + " on " + deliveredOn
	}
	RecordAudit(actor, AuditModuleOrders, "Logged contract note delivery",
		note.Reference+" "+note.OrderNumber, outcome)
	return getContractNote(note.ID)
}

func getContractNote(id string) (*models.ContractNote, error) {
	var note models.ContractNote
	if err := DB.Where("id = ?", id).First(&note).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Contract note not found")
		}
		return nil, err
	}
	// A `date` column scanned into a Go string comes back as a full
	// timestamp — the same quirk every other read in this package
	// normalises. See services/expected_income.go.
	note.TradeDate = normaliseDate(note.TradeDate)
	note.DueDate = normaliseDate(note.DueDate)
	note.SettlementDate = normaliseDate(note.SettlementDate)
	return &note, nil
}

// GetContractNote is the same lookup, exported for a handler returning one
// after a mutation.
func GetContractNote(id string) (*models.ContractNote, error) { return getContractNote(id) }

/* ---- The screen --------------------------------------------------------- */

// ContractNoteLine is one note as the settlements screen reads it.
type ContractNoteLine struct {
	models.ContractNote
	PortfolioName string `json:"portfolio_name,omitempty"`
	ClientName    string `json:"client_name,omitempty"`
	IssuedByName  string `json:"issued_by_name,omitempty"`

	// Issued after the end of the next trading day, or not issued at all
	// and that day already past — a reg 14 breach either way, which is why
	// it is reported rather than left for a reader to work out from dates.
	Late bool `json:"late"`
	// Still to be issued, and the deadline has not passed yet.
	DueToday bool `json:"due_today"`
}

// SettlementsView is what the Settlements & Contract Notes screen opens on:
// the notes themselves, and what the back office is owed by when.
type SettlementsView struct {
	From string `json:"from"`
	To   string `json:"to"`

	Total int `json:"total"`
	// Raised but not yet issued.
	AwaitingIssue int `json:"awaiting_issue"`
	// Issued but not yet logged as delivered.
	AwaitingDelivery int `json:"awaiting_delivery"`
	// Past reg 14's deadline, issued late or not at all.
	Late int `json:"late"`
	// Trades whose settlement date has not yet arrived.
	PendingSettlement int `json:"pending_settlement"`

	Lines []ContractNoteLine `json:"lines"`
}

// SettlementsQuery narrows the screen. Every field is optional.
type SettlementsQuery struct {
	From        string
	To          string
	PortfolioID string
	Status      string
	// Only what is still owed: not yet issued, or issued and not delivered.
	OutstandingOnly bool
}

// BuildSettlementsView reads the notes back, earliest trade first.
func BuildSettlementsView(query SettlementsQuery) (*SettlementsView, error) {
	from := normaliseDate(strings.TrimSpace(query.From))
	to := normaliseDate(strings.TrimSpace(query.To))

	lookup := DB.Model(&models.ContractNote{})
	if from != "" {
		lookup = lookup.Where("trade_date >= ?", from)
	}
	if to != "" {
		lookup = lookup.Where("trade_date <= ?", to)
	}
	if portfolio := strings.TrimSpace(query.PortfolioID); portfolio != "" {
		lookup = lookup.Where("portfolio_id = ?", portfolio)
	}
	if status := strings.ToUpper(strings.TrimSpace(query.Status)); status != "" {
		lookup = lookup.Where("status = ?", status)
	}
	if query.OutstandingOnly {
		lookup = lookup.Where("status IN ?",
			[]string{models.ContractNoteDraft, models.ContractNoteIssued, models.ContractNoteFailed})
	}

	var notes []models.ContractNote
	if err := lookup.Order("trade_date, reference").Find(&notes).Error; err != nil {
		return nil, err
	}

	names, err := userNameLookup()
	if err != nil {
		return nil, err
	}
	clients, err := clientNameLookup()
	if err != nil {
		return nil, err
	}
	portfolioNames, err := portfolioNameLookup()
	if err != nil {
		return nil, err
	}

	today := time.Now().Format(dateLayout)
	view := &SettlementsView{From: from, To: to, Lines: []ContractNoteLine{}}

	for _, note := range notes {
		note.TradeDate = normaliseDate(note.TradeDate)
		note.DueDate = normaliseDate(note.DueDate)
		note.SettlementDate = normaliseDate(note.SettlementDate)

		line := ContractNoteLine{
			ContractNote:  note,
			PortfolioName: portfolioNames[note.PortfolioID],
			ClientName:    clients[note.ClientID],
		}
		if note.IssuedByUserID != nil {
			line.IssuedByName = names[*note.IssuedByUserID]
		}

		switch {
		case note.Status == models.ContractNoteDraft:
			line.Late = note.DueDate < today
			line.DueToday = note.DueDate == today
		case note.IssuedAt != nil:
			line.Late = note.IssuedAt.Format(dateLayout) > note.DueDate
		}

		view.Total++
		if note.Status == models.ContractNoteDraft {
			view.AwaitingIssue++
		}
		if note.Status == models.ContractNoteIssued {
			view.AwaitingDelivery++
		}
		if line.Late {
			view.Late++
		}
		if note.SettlementDate != "" && note.SettlementDate > today {
			view.PendingSettlement++
		}
		view.Lines = append(view.Lines, line)
	}

	return view, nil
}
