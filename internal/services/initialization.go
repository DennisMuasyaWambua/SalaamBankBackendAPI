package services

import (
	"log/slog"
	"os"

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
	dsn := os.Getenv("DB_DSAN_URL")
	if dsn == "" {
		slog.Error("Database DSN not found in environment variables")
	}
	var err error
	DB, err = gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		slog.Error("Failed to connect to database", "error", err)
	}
}

func SynchronizeDatabase() {
	// Synchronize the database schema with the models
	err := DB.AutoMigrate()
	if err != nil {
		slog.Error("Failed to synchronize database", "error", err)
	}
}

func SeedRolesAndUser(){}

