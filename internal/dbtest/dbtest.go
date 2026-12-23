// Package dbtest provides databases for tests that don't need a real one.
package dbtest

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// ErrUnreachable is the error for everything that needs an Unreachable database.
var ErrUnreachable = errors.New("database unreachable")

type refusing struct{}

func (refusing) Connect(context.Context) (driver.Conn, error) { return nil, ErrUnreachable }
func (refusing) Driver() driver.Driver                        { return nil }

// Unreachable returns a database that refuses every connection.
func Unreachable() *gorm.DB {
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sql.OpenDB(refusing{})}),
		&gorm.Config{DisableAutomaticPing: true, SkipDefaultTransaction: true, Logger: logger.Discard})
	if err != nil {
		panic(err)
	}
	return db
}

// Empty returns a database in which queries find nothing. Writes fail.
func Empty() *gorm.DB {
	db := Unreachable()
	err := db.Callback().Query().Replace("gorm:query", func(tx *gorm.DB) {
		if tx.Statement.RaiseErrorOnNotFound {
			tx.AddError(gorm.ErrRecordNotFound)
		}
	})
	if err != nil {
		panic(err)
	}
	return db
}
