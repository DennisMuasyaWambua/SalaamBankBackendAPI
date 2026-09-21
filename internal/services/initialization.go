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
		&models.KycAlert{},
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
	tidyClientIdentifiers()
	slog.Info("Migrations applied successfully!")
}

// tidyClientIdentifiers finishes what AutoMigrate leaves alone on the client
// detail tables. The KRA PIN, ID number and registration number sit under a
// unique index, and a client onboarded before one was known used to be stored
// as "" — so the second such client was refused as a duplicate. Those blanks
// become NULL, which the index ignores. The tables also carry a kr_api_n
// column from before the PIN column was named explicitly; nothing reads or
// writes it, and its own unique index would trip the same way, so it goes.
func tidyClientIdentifiers() {
	tables := map[string][]string{
		"client_individual_details": {"kra_pin", "id_passport_number"},
		"client_corporate_details":  {"kra_pin", "registration_number"},
	}
	for table, columns := range tables {
		for _, column := range columns {
			if err := DB.Exec("UPDATE " + table + " SET " + column + " = NULL WHERE " + column + " = ''").Error; err != nil {
				slog.Error("Failed to null blank client identifiers", "table", table, "column", column, "error", err)
			}
		}
		if DB.Migrator().HasColumn(table, "kr_api_n") {
			if err := DB.Exec("ALTER TABLE " + table + " DROP COLUMN kr_api_n").Error; err != nil {
				slog.Error("Failed to drop stale kr_api_n column", "table", table, "error", err)
			}
		}
	}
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
