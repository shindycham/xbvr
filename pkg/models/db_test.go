package models

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jinzhu/gorm"
	_ "github.com/mattn/go-sqlite3"
)

func openTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	dsn := filepath.Join(t.TempDir(), "test.db")
	db, err := gorm.Open("sqlite3", withSQLiteBusyTimeout(dsn))
	if err != nil {
		t.Fatalf("opening test database: %v", err)
	}
	db.DB().SetMaxOpenConns(8)
	t.Cleanup(func() { db.Close() })

	if err := db.AutoMigrate(&Actor{}, &Tag{}).Error; err != nil {
		t.Fatalf("migrating test database: %v", err)
	}
	return db
}

func TestWithSQLiteBusyTimeout(t *testing.T) {
	tests := []struct {
		name string
		dsn  string
		want string
	}{
		{"plain path", "/tmp/xbvr/main.db", "/tmp/xbvr/main.db?_busy_timeout=30000"},
		{"existing params", "file:/tmp/xbvr/main.db?cache=shared", "file:/tmp/xbvr/main.db?cache=shared&_busy_timeout=30000"},
		{"already configured", "/tmp/xbvr/main.db?_busy_timeout=1000", "/tmp/xbvr/main.db?_busy_timeout=1000"},
		{"in-memory", ":memory:", ":memory:"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := withSQLiteBusyTimeout(tc.dsn); got != tc.want {
				t.Fatalf("withSQLiteBusyTimeout(%q) = %q, want %q", tc.dsn, got, tc.want)
			}
		})
	}
}

func TestGetOrCreateReusesExistingRow(t *testing.T) {
	db := openTestDB(t)

	var first Actor
	if err := GetOrCreate(db, &first, &Actor{Name: "Francii Luscious"}); err != nil {
		t.Fatalf("first GetOrCreate: %v", err)
	}
	if first.ID == 0 {
		t.Fatal("first GetOrCreate did not persist the actor")
	}

	var second Actor
	if err := GetOrCreate(db, &second, &Actor{Name: "Francii Luscious"}); err != nil {
		t.Fatalf("second GetOrCreate: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("second GetOrCreate returned id %d, want %d", second.ID, first.ID)
	}

	var count int
	db.Model(&Actor{}).Where("name = ?", "Francii Luscious").Count(&count)
	if count != 1 {
		t.Fatalf("actor exists %d times, want 1", count)
	}
}

// Scrapers create actors concurrently. Before GetOrCreate existed, a lost
// insert race left a zero-ID actor behind and the following scene save retried
// the duplicate INSERT until log.Fatal killed the process.
func TestGetOrCreateConcurrent(t *testing.T) {
	db := openTestDB(t)

	const workers = 25
	start := make(chan struct{})
	ids := make(chan uint, workers)
	errs := make(chan error, workers)

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			var actor Actor
			err := GetOrCreate(db, &actor, &Actor{Name: "Concurrent Actor"})
			if err != nil {
				errs <- err
				return
			}
			ids <- actor.ID
		}()
	}
	close(start)
	wg.Wait()
	close(ids)
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent GetOrCreate: %v", err)
	}

	var first uint
	for id := range ids {
		if id == 0 {
			t.Fatal("GetOrCreate returned a zero actor id")
		}
		if first == 0 {
			first = id
		} else if id != first {
			t.Fatalf("got actor ids %d and %d for the same name", first, id)
		}
	}

	var count int
	db.Model(&Actor{}).Where("name = ?", "Concurrent Actor").Count(&count)
	if count != 1 {
		t.Fatalf("actor exists %d times, want 1", count)
	}
}

func TestSaveWithRetryReportsUniqueViolation(t *testing.T) {
	db := openTestDB(t)

	existing := Actor{Name: "Existing Actor"}
	if err := db.Create(&existing).Error; err != nil {
		t.Fatalf("creating actor: %v", err)
	}

	stale := Actor{Name: "Existing Actor"}
	done := make(chan error, 1)
	go func() {
		done <- SaveWithRetry(db, &stale)
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("SaveWithRetry accepted a duplicate actor")
		}
		if !isUniqueViolation(err) {
			t.Fatalf("SaveWithRetry returned %v, want a unique violation", err)
		}
	case <-time.After(10 * time.Second):
		// A deterministic unique violation must not be retried for long.
		t.Fatal("SaveWithRetry kept retrying a unique violation")
	}
}
