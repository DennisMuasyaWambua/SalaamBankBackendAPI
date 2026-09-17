package services

import (
	"log/slog"
	"os"

	"fundmanagementbackend/internal/models"

	"github.com/joho/godotenv"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

var DB *gorm.DB

func LoadConfiguration() {
	// loading environment variables
	err := godotenv.Load()
	if err != nil {
		slog.Error("Error loading .env file")
	}

}
func ConnectToDatabase() {
	dsn := os.Getenv("DB_DSN_URL")
	if dsn == "" {
		slog.Error("Database DSN not found in environment variables")
	}
	var err error
	DB, err = gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		slog.Error("Failed to connect to database", "error", err)
	}
	slog.Info("Successfully connected to the database")
}

func SynchronizeDatabase() {
	// Synchronize the database schema with the models
	err := DB.AutoMigrate(
		&models.User{},
		&models.Role{},
		&models.PasswordResetToken{},
		&models.ClientProfile{},
		&models.Permission{},
		&models.ClientIndividualDetail{},
		&models.ClientCorporateDetail{},
		&models.CorporateBeneficialOwner{},
		&models.ClientBankAccount{},
		&models.KycDocumentChecklist{},
		&models.ClientInvestmentObjective{},
		&models.Custodian{},
		&models.Portfolio{},
		&models.IPSMandate{},
		&models.Document{},
		&models.Property{},
		&models.Tenant{},
		&models.Lease{},
		&models.PropertyValuation{},
		&models.Order{},
		&models.ApprovalRequest{},
		&models.LedgerAccount{},
		&models.Transaction{},
		&models.JournalEntry{},
		&models.Invoice{},
		&models.Bill{},
		&models.AuditLog{},
		&models.ExchangeRate{},
	)
	if err != nil {
		slog.Error("Failed to synchronize database", "error", err)
	}
	slog.Info("Migrations applied successfully!")
}

func SeedRolesAndUser() {
	roles := []models.Role{
		{Name: "RISK"},
		{Name: "ADMIN"},
		{Name: "ACCOUNT"},
		{Name: "FINANCE MANAGER"},
		{Name: "LEGAL"},
		{Name: "DIRECTOR"},
		{Name: "DEFAULT USER"},
		{Name: "CEO"},
	}

	for _, role := range roles {
		if err := DB.Where("name = ?", role.Name).FirstOrCreate(&role).Error; err != nil {
			slog.Error("Failed to seed role", "role", role.Name, "error", err)
			return
		}
	}

	slog.Info("Roles seeded successfully")
}
