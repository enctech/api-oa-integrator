package database

import (
	"database/sql"
	"fmt"
	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	_ "github.com/lib/pq"
	"github.com/spf13/viper"
	"go.uber.org/zap"
	"sync"
	"time"
)

var lock = &sync.Mutex{}
var singleInstance *sql.DB

func InitDatabase() error {
	if singleInstance == nil {
		lock.Lock()
		defer lock.Unlock()
		if singleInstance == nil {
			db, err := sql.Open("postgres", viper.GetString("database.url"))
			if err != nil {
				zap.L().Sugar().Errorf("failed open db %v", err)
				return err
			}
			// database/sql keeps only 2 idle connections by default, so every
			// burst of OA jobs, log flushes and dashboard queries re-dialed
			// Postgres. Open connections stay unlimited, as before.
			db.SetMaxIdleConns(20)
			db.SetConnMaxIdleTime(5 * time.Minute)
			err = db.Ping()
			if err != nil {
				zap.L().Sugar().Errorf("failed ping db %v", err)
				return err
			}
			driver, err := postgres.WithInstance(db, &postgres.Config{})
			if err != nil {
				zap.L().Sugar().Errorf("failed postgres.WithInstance %v", err)
				return err
			}
			m, err := migrate.NewWithDatabaseInstance(
				"file://"+viper.GetString("migrations"),
				"postgres", driver)
			if err != nil {
				zap.L().Sugar().Errorf("failed NewWithDatabaseInstance up %v", err)
				return err
			}
			err = m.Up()
			if err != nil {
				zap.L().Sugar().Errorf("failed migrate up %v", err)
			}
			singleInstance = db
		} else {
			fmt.Println("Single instance already created.")
		}
	} else {
		fmt.Println("Single instance already created.")
	}
	return nil
}

func D() *sql.DB {
	return singleInstance
}
