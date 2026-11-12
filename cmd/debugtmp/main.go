package main

import (
	"fmt"
	"os"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/services"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func str(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

// displayName mirrors services.clientDisplayName, which is unexported: a
// throwaway inspector is not a reason to widen that package's public surface.
func displayName(profile models.ClientProfile) string {
	if profile.IndividualDetails != nil && profile.IndividualDetails.FullLegalName != "" {
		return profile.IndividualDetails.FullLegalName
	}
	if profile.CorporateDetails != nil && profile.CorporateDetails.CompanyName != "" {
		return profile.CorporateDetails.CompanyName
	}
	return "Unnamed client"
}

func main() {
	db, err := gorm.Open(postgres.Open(os.Getenv("SMOKE_DSN")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		panic(err)
	}
	services.DB = db

	var classes []models.AssetClass
	db.Order("sort_order").Find(&classes)
	fmt.Println("=== asset classes ===", len(classes))
	for _, c := range classes {
		fmt.Printf("%s code=%-15s name=%-20s active=%v\n", c.ID, c.Code, c.Name, c.Active)
	}

	var txns []models.Transaction
	db.Order("txn_date").Find(&txns)
	fmt.Println("=== transactions ===")
	for _, t := range txns {
		fmt.Printf("%s %-8s %-10s dr=%s cr=%s amt=%.2f order=%s client=%s portfolio=%s\n",
			t.TxnDate[:10], t.TxnType, t.Status, t.DebitAccount, t.CreditAccount,
			t.BaseAmount, str(t.OrderID), str(t.ClientID), str(t.PortfolioID))
	}

	var clients []models.ClientProfile
	db.Preload("IndividualDetails").Preload("CorporateDetails").Find(&clients)
	fmt.Println("\n=== clients ===", len(clients))
	for _, c := range clients {
		fmt.Printf("%s  %s\n", c.ClientID, displayName(c))
	}

	var portfolios []models.Portfolio
	db.Find(&portfolios)
	fmt.Println("\n=== portfolios ===", len(portfolios))
	for _, p := range portfolios {
		fmt.Printf("%s client=%s aum=%.2f cash=%.2f\n", p.ID, p.ClientID, p.AUM, p.CashBalance)
	}

	var orders []models.Order
	db.Find(&orders)
	fmt.Println("\n=== orders ===", len(orders))
	for _, o := range orders {
		fmt.Printf("%s %-22s portfolio=%s amt=%.2f rate=%.2f status=%s\n",
			o.ID, o.AssetClass, o.PortfolioID, o.Amount, o.PriceRate, o.Status)
	}
}
