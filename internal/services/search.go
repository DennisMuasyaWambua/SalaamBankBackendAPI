package services

import (
	"fmt"
	"strings"

	"fundmanagementbackend/internal/models"
)

// Result types the global search returns. The frontend maps each onto the
// screen and row that shows it.
const (
	SearchTypeClient      = "client"
	SearchTypePortfolio   = "portfolio"
	SearchTypeCustodian   = "custodian"
	SearchTypeOrder       = "order"
	SearchTypeTransaction = "transaction"
	SearchTypeUser        = "user"
)

// searchLimit caps each group; the box is for jumping to a record, not
// paging through a register.
const searchLimit = 5

// SearchMinLength keeps one-character queries from matching everything.
const SearchMinLength = 2

// SearchHit is one match. Title is what to show, Subtitle the line under it,
// and the frontend builds the link from Type and ID. AssetClass is set on
// orders so a financing facility can open on the financing screen rather
// than the general blotter.
type SearchHit struct {
	Type       string `json:"type"`
	ID         string `json:"id"`
	Title      string `json:"title"`
	Subtitle   string `json:"subtitle"`
	AssetClass string `json:"asset_class,omitempty"`
}

type SearchResponse struct {
	Query   string      `json:"query"`
	Results []SearchHit `json:"results"`
}

// Search looks the term up across every register the caller may read.
// Groups the caller's role cannot see are simply absent — a search box must
// not reveal that a client exists to someone who cannot open the client
// screen. Each lookup is a case-insensitive contains-match on the fields a
// person would actually type: names, references, ISINs, emails.
func Search(actor *models.User, query string) (*SearchResponse, error) {
	query = strings.TrimSpace(query)
	response := &SearchResponse{Query: query, Results: []SearchHit{}}
	if len([]rune(query)) < SearchMinLength {
		return response, nil
	}
	pattern := "%" + escapeLike(query) + "%"

	if actor.HasPermission(PermClientsRead) {
		hits, err := searchClients(pattern)
		if err != nil {
			return nil, err
		}
		response.Results = append(response.Results, hits...)
	}
	if actor.HasPermission(PermPortfoliosRead) {
		hits, err := searchPortfolios(pattern)
		if err != nil {
			return nil, err
		}
		response.Results = append(response.Results, hits...)

		hits, err = searchCustodians(pattern)
		if err != nil {
			return nil, err
		}
		response.Results = append(response.Results, hits...)
	}
	if actor.HasPermission(PermOrdersRead) {
		hits, err := searchOrders(pattern)
		if err != nil {
			return nil, err
		}
		response.Results = append(response.Results, hits...)
	}
	if actor.HasPermission(PermAccountingRead) {
		hits, err := searchTransactions(pattern)
		if err != nil {
			return nil, err
		}
		response.Results = append(response.Results, hits...)
	}
	if actor.HasPermission(PermAdminUsers) {
		hits, err := searchUsers(pattern)
		if err != nil {
			return nil, err
		}
		response.Results = append(response.Results, hits...)
	}
	return response, nil
}

func searchClients(pattern string) ([]SearchHit, error) {
	var profiles []models.ClientProfile
	err := DB.Preload("IndividualDetails").Preload("CorporateDetails").
		Joins("LEFT JOIN client_individual_details i ON i.client_id = client_profiles.client_id").
		Joins("LEFT JOIN client_corporate_details c ON c.client_id = client_profiles.client_id").
		Where(`i.full_legal_name ILIKE @p OR i.kra_pin ILIKE @p OR i.id_passport_number ILIKE @p
			OR c.company_name ILIKE @p OR c.registration_number ILIKE @p OR c.kra_pin ILIKE @p
			OR client_profiles.client_id::text ILIKE @p`, map[string]any{"p": pattern}).
		Order("client_profiles.created_at DESC").Limit(searchLimit).Find(&profiles).Error
	if err != nil {
		return nil, err
	}
	hits := make([]SearchHit, 0, len(profiles))
	for _, profile := range profiles {
		hits = append(hits, SearchHit{
			Type:     SearchTypeClient,
			ID:       profile.ClientID,
			Title:    clientDisplayName(profile),
			Subtitle: joinParts(titleWord(profile.ClientType), titleWord(profile.OnboardingStatus), "Client"),
		})
	}
	return hits, nil
}

func searchPortfolios(pattern string) ([]SearchHit, error) {
	summaries, err := listPortfoliosMatching(pattern)
	if err != nil {
		return nil, err
	}
	hits := make([]SearchHit, 0, len(summaries))
	for _, portfolio := range summaries {
		hits = append(hits, SearchHit{
			Type:     SearchTypePortfolio,
			ID:       portfolio.ID,
			Title:    portfolio.Name,
			Subtitle: joinParts(portfolio.ClientName, portfolio.MandateType, portfolio.Custodian, "Portfolio"),
		})
	}
	return hits, nil
}

// listPortfoliosMatching is ListPortfolios narrowed to a search pattern; the
// client name is looked up the same way so the subtitle can carry it.
func listPortfoliosMatching(pattern string) ([]PortfolioSummary, error) {
	var portfolios []models.Portfolio
	err := DB.Where("name ILIKE @p OR mandate_type ILIKE @p OR custodian ILIKE @p OR id::text ILIKE @p",
		map[string]any{"p": pattern}).
		Order("created_at DESC").Limit(searchLimit).Find(&portfolios).Error
	if err != nil {
		return nil, err
	}
	if len(portfolios) == 0 {
		return nil, nil
	}
	clientIDs := make([]string, 0, len(portfolios))
	for _, portfolio := range portfolios {
		clientIDs = append(clientIDs, portfolio.ClientID)
	}
	var profiles []models.ClientProfile
	if err := DB.Preload("IndividualDetails").Preload("CorporateDetails").
		Where("client_id IN ?", clientIDs).Find(&profiles).Error; err != nil {
		return nil, err
	}
	names := make(map[string]string, len(profiles))
	for _, profile := range profiles {
		names[profile.ClientID] = clientDisplayName(profile)
	}
	summaries := make([]PortfolioSummary, 0, len(portfolios))
	for _, portfolio := range portfolios {
		summaries = append(summaries, PortfolioSummary{Portfolio: portfolio, ClientName: names[portfolio.ClientID]})
	}
	return summaries, nil
}

func searchCustodians(pattern string) ([]SearchHit, error) {
	var custodians []models.Custodian
	err := DB.Where("name ILIKE @p OR contact_name ILIKE @p OR contact_email ILIKE @p", map[string]any{"p": pattern}).
		Order("active DESC, name").Limit(searchLimit).Find(&custodians).Error
	if err != nil {
		return nil, err
	}
	hits := make([]SearchHit, 0, len(custodians))
	for _, custodian := range custodians {
		status := "Active"
		if !custodian.Active {
			status = "Inactive"
		}
		hits = append(hits, SearchHit{
			Type:     SearchTypeCustodian,
			ID:       custodian.ID,
			Title:    custodian.Name,
			Subtitle: joinParts("Custodian", custodian.ContactName, status),
		})
	}
	return hits, nil
}

func searchOrders(pattern string) ([]SearchHit, error) {
	var orders []models.Order
	err := DB.Where("instrument_id ILIKE @p OR counterparty ILIKE @p OR asset_class ILIKE @p OR id::text ILIKE @p",
		map[string]any{"p": pattern}).
		Order("created_at DESC").Limit(searchLimit).Find(&orders).Error
	if err != nil {
		return nil, err
	}
	hits := make([]SearchHit, 0, len(orders))
	for _, order := range orders {
		hits = append(hits, SearchHit{
			Type:       SearchTypeOrder,
			ID:         order.ID,
			Title:      firstNonEmpty(order.InstrumentID, shortID(order.ID)),
			Subtitle:   joinParts(order.AssetClass, order.Side, formatAmount(order.Amount), titleWord(order.Status), order.Counterparty),
			AssetClass: order.AssetClass,
		})
	}
	return hits, nil
}

func searchTransactions(pattern string) ([]SearchHit, error) {
	var transactions []models.Transaction
	err := DB.Where("reference ILIKE @p OR narration ILIKE @p OR txn_type ILIKE @p OR id::text ILIKE @p",
		map[string]any{"p": pattern}).
		Order("created_at DESC").Limit(searchLimit).Find(&transactions).Error
	if err != nil {
		return nil, err
	}
	hits := make([]SearchHit, 0, len(transactions))
	for _, transaction := range transactions {
		hits = append(hits, SearchHit{
			Type:     SearchTypeTransaction,
			ID:       transaction.ID,
			Title:    firstNonEmpty(transaction.Reference, shortID(transaction.ID)),
			Subtitle: joinParts(titleWord(transaction.TxnType), formatAmount(transaction.Amount), titleWord(transaction.Status), transaction.Narration),
		})
	}
	return hits, nil
}

func searchUsers(pattern string) ([]SearchHit, error) {
	var users []models.User
	err := DB.Preload("Role").Where("name ILIKE @p OR email ILIKE @p", map[string]any{"p": pattern}).
		Order("name").Limit(searchLimit).Find(&users).Error
	if err != nil {
		return nil, err
	}
	hits := make([]SearchHit, 0, len(users))
	for _, user := range users {
		status := ""
		if user.IsSuspended() {
			status = "Suspended"
		}
		hits = append(hits, SearchHit{
			Type:     SearchTypeUser,
			ID:       fmt.Sprintf("%d", user.ID),
			Title:    user.Name,
			Subtitle: joinParts(user.Email, user.Role.Name, status),
		})
	}
	return hits, nil
}

// escapeLike neutralises the LIKE wildcards in a user's term so "100%" looks
// for a literal percent sign. Postgres's default escape character is a
// backslash.
func escapeLike(term string) string {
	term = strings.ReplaceAll(term, `\`, `\\`)
	term = strings.ReplaceAll(term, "%", `\%`)
	term = strings.ReplaceAll(term, "_", `\_`)
	return term
}

func joinParts(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, " · ")
}

// titleWord turns a stored constant such as PENDING_APPROVAL into "Pending approval".
func titleWord(value string) string {
	value = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(value), "_", " "))
	if value == "" {
		return ""
	}
	return strings.ToUpper(value[:1]) + value[1:]
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func formatAmount(amount float64) string {
	if amount == 0 {
		return ""
	}
	return fmt.Sprintf("KSh %.2f", amount)
}
