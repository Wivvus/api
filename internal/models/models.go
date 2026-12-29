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

// UseDB replaces the database that the repos use until restore is called. It is
// for tests in any package; the API itself uses ConnectDB.
func UseDB(replacement *gorm.DB) (restore func()) {
	original := db
	db = replacement
	return func() { db = original }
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
	for _, model := range []any{
		&User{},
		&Event{},
		&Attendance{},
		&EmailVerificationToken{},
		&Rating{},
		&EventOption{},
		&RideDetails{},
		&PadelDetails{},
		&PinAddress{},
		&AdminAction{},
	} {
		if err := db.AutoMigrate(model); err != nil {
			log.Printf("failed to migrate %T: %v", model, err)
		}
	}

	BackfillEventTimezones()
	DeleteRatingsOfDeletedUsers()
}
