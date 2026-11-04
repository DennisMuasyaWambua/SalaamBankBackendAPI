package main

// Throwaway: applies the boot-time schema to a copy of the live database so
// the Sprint 7 tests have the tables and the trigger. Deleted after use.

import (
	"fmt"
	"os"

	"fundmanagementbackend/internal/services"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func main() {
	db, err := gorm.Open(postgres.Open(os.Getenv("MIGRATE_DSN")),
		&gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		panic(err)
	}
	services.DB = db
	services.SynchronizeDatabase()
	services.SeedPermissions()
	fmt.Println("MIGRATED")
}
