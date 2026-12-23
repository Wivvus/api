package models

import (
	"log"
	"os"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var (
	db *gorm.DB
)

type Location struct {
	Lat  float64 `json:"lat"`
	Long float64 `json:"long"`
}

func PingDB() error {
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Ping()
}

func ConnectDB(dsn string) {
	var err error
	db, err = gorm.Open(postgres.Open(dsn), &gorm.Config{
		// GORM's default logger settings, except that query values are kept out
		// of the logs and records that are not found are not logged.
		Logger: logger.New(log.New(os.Stdout, "\r\n", log.LstdFlags), logger.Config{
			SlowThreshold:             200 * time.Millisecond,
			LogLevel:                  logger.Warn,
			Colorful:                  true,
			ParameterizedQueries:      true,
			IgnoreRecordNotFoundError: true,
		}),
	})
	if err != nil {
		panic("failed to connect database")
	}

	// Migrate the schema
	db.AutoMigrate(&User{})
	db.AutoMigrate(&Event{})
	db.AutoMigrate(&Attendance{})
	db.AutoMigrate(&EmailVerificationToken{})
	db.AutoMigrate(&Rating{})
	db.AutoMigrate(&EventOption{})
	db.AutoMigrate(&RideDetails{})
	db.AutoMigrate(&PinAddress{})

	BackfillEventTimezones()
}
