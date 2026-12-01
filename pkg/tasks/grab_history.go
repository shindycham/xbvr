package tasks

import (
	"encoding/json"
	"sort"
	"sync"
	"time"

	"github.com/jinzhu/gorm"

	"github.com/xbapps/xbvr/pkg/models"
)

// Grab history
// ------------
//
// A grab is handed to an external download client, but its progress and its
// result are tracked in memory. Re-adopting a running job only works for
// clients that can store xbvr's ref; SABnzbd and NZBGet cannot, so a restart
// used to lose every NZB download, running or finished. The snapshots are
// therefore persisted like the provider downloads: active entries so the poller
// can pick the job back up, terminal entries so the Downloads page still shows
// what happened.
//
// The generic shape mirrors download_history.go; the two lists are separate
// because grabs carry client job ids and can be resumed, while a provider
// download cannot.

const (
	grabHistoryKey   = "grab-history"
	grabHistoryLimit = 250

	// A grab missing from its client for this many consecutive polls is gone:
	// the user removed it from the client, or imported and cleared it while
	// xbvr was down. It must not stay "downloading" forever.
	grabMissingPollLimit = 5
)

// grabHistoryStore is a seam so tests can exercise load and save without a
// database.
var grabHistoryStore = struct {
	load func() ([]Grab, error)
	save func([]Grab) error
}{
	load: loadGrabHistoryFromDB,
	save: saveGrabHistoryToDB,
}

var (
	grabPersistMu     sync.Mutex
	grabHistoryLoaded bool
)

// LoadGrabHistory restores the grabs from before this process started.
//
// A grab that was still queued or downloading is kept active: the job is still
// in the download client and the poller will either refresh it or, after a few
// empty polls, mark it failed. An import that was in progress cannot be resumed
// safely, so it is marked failed rather than importing a second time.
func LoadGrabHistory() {
	if grabHistoryLoaded {
		return
	}
	grabHistoryLoaded = true

	entries, err := grabHistoryStore.load()
	if err != nil {
		log.WithField("task", "grab").Warnf("Could not load grab history: %s", err)
		return
	}
	if len(entries) == 0 {
		return
	}

	now := time.Now()
	interruptedImport := 0
	changed := false

	grabStore.mu.Lock()
	for _, entry := range entries {
		if entry.ID == "" {
			continue
		}
		if _, ok := grabStore.grabs[entry.ID]; ok {
			continue
		}
		snap := entry
		if snap.Status == GrabStatusImporting {
			snap.Status = GrabStatusFailed
			snap.Error = "Import was interrupted by a restart"
			if snap.FinishedAt.IsZero() {
				snap.FinishedAt = now
			}
			interruptedImport++
			changed = true
		}
		// Speed and ETA describe the moment before the restart. The next poll
		// refreshes them for an active grab instead of showing stale figures.
		snap.Speed = 0
		snap.ETA = 0
		if snap.Status == GrabStatusCompleted && snap.Destination != "" && mappingNeedsRefresh(snap.Mapping) {
			snap.Mapping = lookupFileMapping(snap.Destination)
			changed = true
		}
		grabStore.grabs[snap.ID] = &grabState{snapshot: snap}
	}
	grabStore.mu.Unlock()

	if interruptedImport > 0 {
		log.WithField("task", "grab").Infof("Marked %d import(s) as interrupted by the restart", interruptedImport)
	}
	if changed {
		saveGrabHistory()
	}
}

// saveGrabHistory writes the current snapshots to the database. It is called
// when a grab is created or adopted, reaches a terminal state or is removed.
func saveGrabHistory() {
	// Loading is what turns persistence on. That keeps unit tests, which never
	// load, from writing to the real database.
	if !grabHistoryLoaded {
		return
	}

	grabPersistMu.Lock()
	defer grabPersistMu.Unlock()

	entries := currentGrabSnapshots()
	entries = trimGrabHistory(entries)
	if err := grabHistoryStore.save(entries); err != nil {
		log.WithField("task", "grab").Warnf("Could not save grab history: %s", err)
	}
}

func currentGrabSnapshots() []Grab {
	grabStore.mu.Lock()
	states := make([]*grabState, 0, len(grabStore.grabs))
	for _, state := range grabStore.grabs {
		states = append(states, state)
	}
	grabStore.mu.Unlock()

	out := make([]Grab, 0, len(states))
	for _, state := range states {
		out = append(out, state.pub())
	}
	return out
}

func trimGrabHistory(entries []Grab) []Grab {
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].StartedAt.Equal(entries[j].StartedAt) {
			return entries[i].ID < entries[j].ID
		}
		return entries[i].StartedAt.After(entries[j].StartedAt)
	})
	if len(entries) > grabHistoryLimit {
		entries = entries[:grabHistoryLimit]
	}
	return entries
}

func loadGrabHistoryFromDB() ([]Grab, error) {
	db, err := models.GetDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()

	var obj models.KV
	if err := db.Where(&models.KV{Key: grabHistoryKey}).First(&obj).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	if obj.Value == "" {
		return nil, nil
	}

	var entries []Grab
	if err := json.Unmarshal([]byte(obj.Value), &entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func saveGrabHistoryToDB(entries []Grab) error {
	data, err := json.Marshal(entries)
	if err != nil {
		return err
	}

	db, err := models.GetDB()
	if err != nil {
		return err
	}
	defer db.Close()

	obj := models.KV{Key: grabHistoryKey, Value: string(data)}
	return models.SaveWithRetry(db, &obj)
}

// noteGrabMissing counts a poll in which the client did not report the job, and
// reports whether the grab should now be treated as gone.
func noteGrabMissing(state *grabState) bool {
	state.mu.Lock()
	state.missing++
	missing := state.missing
	state.mu.Unlock()
	return missing >= grabMissingPollLimit
}

func clearGrabMissing(state *grabState) {
	state.mu.Lock()
	state.missing = 0
	state.mu.Unlock()
}
