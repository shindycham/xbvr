package models

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/avast/retry-go/v4"
	"github.com/jinzhu/gorm"
	_ "github.com/jinzhu/gorm/dialects/mysql"
	_ "github.com/jinzhu/gorm/dialects/sqlite"
	_ "github.com/mattn/go-sqlite3"
	"github.com/thoas/go-funk"
	"github.com/xbapps/xbvr/pkg/common"
	"github.com/xo/dburl"
)

var log = &common.Log
var dbConn *dburl.URL
var supportedDB = []string{"mysql", "sqlite3"}
var commonConnection *gorm.DB
var sqlitePragmas sync.Once

// Retry policy for database writes. SQLite's own busy timeout does most of the
// waiting, so a handful of attempts with a short backoff is enough for the
// errors that bypass it (deadlock detection, a raced unique insert); a bounded
// retry also means a permanently failing statement cannot stall a scrape.
const (
	dbRetryAttempts = 5
	dbRetryDelay    = 100 * time.Millisecond
	dbRetryMaxDelay = 1 * time.Second
	dbBusyTimeout   = 30 * time.Second
)

func parseDBConnString() {
	var err error
	dbConn, err = dburl.Parse(common.DATABASE_URL)
	if err != nil {
		log.Fatal("Error parsing database connection ", common.DATABASE_URL, err)
	}
	_, ok := gorm.GetDialect(dbConn.Driver)
	if !ok || !funk.Contains(supportedDB, dbConn.Driver) {
		log.Fatal("Unsupported database: ", dbConn.Short())
	}
	if dbConn.Driver == "sqlite3" {
		dbConn.DSN = withSQLiteBusyTimeout(dbConn.DSN)
	}
}

// withSQLiteBusyTimeout lets SQLite wait for a concurrent writer instead of
// failing the statement with "database is locked". go-sqlite3 applies the
// timeout per connection, so it has to travel in the DSN rather than in a
// single PRAGMA.
func withSQLiteBusyTimeout(dsn string) string {
	if dsn == ":memory:" || strings.HasPrefix(dsn, "file::memory:") {
		return dsn
	}
	if strings.Contains(dsn, "_busy_timeout=") || strings.Contains(dsn, "busy_timeout=") {
		return dsn
	}
	separator := "?"
	if strings.Contains(dsn, "?") {
		separator = "&"
	}
	return dsn + separator + "_busy_timeout=" + strconv.Itoa(int(dbBusyTimeout/time.Millisecond))
}

// configureSQLite switches the database to WAL. In the default rollback
// journal mode a single long read (a UI count over the whole library, for
// example) blocks every writer until it finishes, which is where the bursts of
// "database is locked" during a scrape come from. WAL is stored in the
// database file, so it only has to be enabled once; when the file system does
// not support it we keep the current mode instead of failing to start.
func configureSQLite(db *gorm.DB) {
	if dbConn == nil || dbConn.Driver != "sqlite3" {
		return
	}
	sqlitePragmas.Do(func() {
		var journalMode string
		if err := db.Raw("PRAGMA journal_mode = WAL").Row().Scan(&journalMode); err != nil {
			log.Warn("Could not enable SQLite WAL mode, keeping the current journal: ", err)
			return
		}
		if !strings.EqualFold(journalMode, "wal") {
			log.Warn("SQLite did not enable WAL mode, journal mode is ", journalMode)
			return
		}
		log.Info("SQLite journal mode: WAL")
	})
}

func GetDBConn() *dburl.URL {
	return dbConn
}

func isRetryableDBError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, retryable := range []string{
		"database is locked",
		"database table is locked",
		"database schema is locked",
		"database is busy",
		"lock wait timeout",
		"deadlock found",
		"disk i/o error",
		"database is closed",
	} {
		if strings.Contains(msg, retryable) {
			return true
		}
	}
	return false
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "duplicate entry") ||
		strings.Contains(msg, "duplicate key")
}

// SaveWithRetry persists a record, retrying transient SQLite/MySQL locking
// errors. A save that still fails is reported and returned to the caller; it
// must never terminate the process, because a single busy database would
// otherwise take down the whole instance (and every running download) with it.
func SaveWithRetry(db *gorm.DB, i interface{}) error {
	err := retry.Do(
		func() error {
			return db.Save(i).Error
		},
		retry.Attempts(dbRetryAttempts),
		retry.Delay(dbRetryDelay),
		retry.MaxDelay(dbRetryMaxDelay),
		retry.RetryIf(isRetryableDBError),
		retry.LastErrorOnly(true),
	)

	if err != nil {
		log.Errorf("Failed to save %T: %v", i, err)
	}

	return err
}

// GetOrCreate returns the first record matching where and creates it if it does
// not exist. gorm's FirstOrCreate cannot be used here: when the initial SELECT
// fails with "database is locked" it returns that error and leaves the zero
// value behind, and when another writer inserts the same unique value between
// the SELECT and the INSERT it returns a UNIQUE constraint error. Callers used
// to ignore both, kept an actor/tag with ID 0 in a scene, and the next save
// retried the duplicate INSERT until log.Fatal stopped the process.
func GetOrCreate(db *gorm.DB, out interface{}, where interface{}) error {
	return retry.Do(
		func() error {
			tx := db.Where(where).FirstOrCreate(out)
			if tx.Error == nil {
				return nil
			}
			if !isUniqueViolation(tx.Error) {
				return tx.Error
			}
			// Another writer won the insert race; read the row it created.
			return db.Where(where).First(out).Error
		},
		retry.Attempts(dbRetryAttempts),
		retry.Delay(dbRetryDelay),
		retry.MaxDelay(dbRetryMaxDelay),
		retry.RetryIf(isRetryableDBError),
		retry.LastErrorOnly(true),
	)
}

func GetDB() (*gorm.DB, error) {
	if common.EnvConfig.DebugSQL {
		log.Debug("Getting DB handle from ", common.GetCallerFunctionName())
	}

	var db *gorm.DB
	var err error

	err = retry.Do(
		func() error {
			db, err = gorm.Open(dbConn.Driver, dbConn.DSN)
			if err != nil {
				return err
			}
			db.LogMode(common.EnvConfig.DebugSQL)
			configureSQLite(db)
			return nil
		},
	)

	if err != nil {
		log.Fatal("Failed to connect to database ", err)
	}

	return db, nil
}

func GetCommonDB() (*gorm.DB, error) {
	if common.EnvConfig.DebugSQL {
		log.Debug("Getting Common DB handle from ", common.GetCallerFunctionName())
	}

	var err error

	if commonConnection != nil {
		return commonConnection, nil
	}
	err = retry.Do(
		func() error {
			commonConnection, err = gorm.Open(dbConn.Driver, dbConn.DSN)
			if err != nil {
				return err
			}
			commonConnection.LogMode(common.EnvConfig.DebugSQL)
			commonConnection.DB().SetConnMaxIdleTime(4 * time.Minute)
			if common.DBConnectionPoolSize > 0 {
				commonConnection.DB().SetMaxOpenConns(common.DBConnectionPoolSize)
			}
			configureSQLite(commonConnection)
			return nil
		},
	)

	if err != nil {
		log.Fatal("Failed to connect to database ", err)
	}

	return commonConnection, nil
}

// Lock functions

func CreateLock(lock string) {
	obj := KV{Key: "lock-" + lock, Value: "1"}
	obj.Save()

	common.PublishWS("lock.change", map[string]interface{}{"name": lock, "locked": true})
}

func CheckLock(lock string) bool {
	db, _ := GetDB()
	defer db.Close()

	var obj KV
	err := db.Where(&KV{Key: "lock-" + lock}).First(&obj).Error

	return err == nil
}

func RemoveLock(lock string) {
	db, _ := GetDB()
	defer db.Close()

	var obj KV
	db.Where(&KV{Key: "lock-" + lock}).Delete(&obj)

	common.PublishWS("lock.change", map[string]interface{}{"name": lock, "locked": false})
}

func RemoveAllLocks() {
	db, _ := GetDB()
	defer db.Close()

	var locks []KV
	err := db.Where("`key` like 'lock-%'").Find(&locks).Error
	if err != nil {
		return
	}

	for _, lock := range locks {
		lockName := strings.Replace(lock.Key, "lock-", "", 1)
		RemoveLock(lockName)
	}
}

func init() {
	common.InitPaths()
	common.InitLogging()
	parseDBConnString()
	GetCommonDB()
}
