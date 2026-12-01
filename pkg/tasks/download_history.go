package tasks

import (
	"encoding/json"
	"sort"
	"sync"
	"time"

	"github.com/jinzhu/gorm"

	"github.com/xbapps/xbvr/pkg/models"
)

// Download history
// ----------------
//
// A download is streamed straight to disk by this process, so there is no
// external client that could remember it for us. Without persistence the
// "All downloads" list was rebuilt from an empty map on every start, which made
// the history look as if it had been deleted whenever the container restarted.
//
// The snapshots are stored as one JSON value in the KV table rather than as
// their own table: they are only ever read and written as a whole list, and the
// KV table already exists in every database, so no migration is needed. Only
// the start and the end of a download are written; progress ticks stay in
// memory, because losing at most one second of progress on a hard kill is not
// worth a database write every second.

const (
	downloadHistoryKey = "download-history"
	// Old entries are dropped from the persisted list once it grows past this.
	// The list is the download history, not an audit log, and every entry can
	// be removed by hand from the Downloads page.
	downloadHistoryLimit = 250
)

// downloadHistoryStore is a seam so tests can exercise load and save without a
// database. The real implementation reads and writes the KV row.
var downloadHistoryStore = struct {
	load func() ([]Download, error)
	save func([]Download) error
}{
	load: loadDownloadHistoryFromDB,
	save: saveDownloadHistoryToDB,
}

var (
	downloadPersistMu     sync.Mutex
	downloadHistoryLoaded bool
)

// LoadDownloadHistory restores the downloads from before this process started.
//
// A download that was still running when the process stopped cannot be resumed:
// the HTTP request is gone together with its context. It is kept in the history
// as failed with an explanatory error instead of silently disappearing, so the
// list is complete after a restart and the user can tell what happened.
func LoadDownloadHistory() {
	if downloadHistoryLoaded {
		return
	}
	downloadHistoryLoaded = true

	entries, err := downloadHistoryStore.load()
	if err != nil {
		log.WithField("task", "download").Warnf("Could not load download history: %s", err)
		return
	}
	if len(entries) == 0 {
		return
	}

	now := time.Now()
	interrupted := 0
	changed := false

	downloads.mu.Lock()
	for _, entry := range entries {
		if entry.ID == "" {
			continue
		}
		// Never replace a live download that is already tracked. This only
		// matters if LoadDownloadHistory is called after a download started.
		if _, ok := downloads.downloads[entry.ID]; ok {
			continue
		}
		snap := entry
		if isActiveStatus(snap.Status) {
			snap.Status = DownloadStatusFailed
			snap.Error = "Download was interrupted by a restart"
			snap.Speed = 0
			snap.ETA = 0
			if snap.FinishedAt.IsZero() {
				snap.FinishedAt = now
			}
			interrupted++
			changed = true
		}
		// A completed download from before this metadata existed, or one that
		// was interrupted between the transfer and the mapping check, gets its
		// mapping status resolved now.
		if snap.Status == DownloadStatusCompleted && snap.Destination != "" && mappingNeedsRefresh(snap.Mapping) {
			snap.Mapping = lookupFileMapping(snap.Destination)
			changed = true
		}
		downloads.downloads[snap.ID] = &downloadState{snapshot: snap, lastTime: now}
	}
	downloads.mu.Unlock()

	if interrupted > 0 {
		// Persist the corrected statuses, otherwise every later start would
		// report the same downloads as interrupted all over again.
		log.WithField("task", "download").Infof("Marked %d download(s) as interrupted by the restart", interrupted)
	}
	if changed {
		saveDownloadHistory()
	}
}

// saveDownloadHistory writes the current snapshots to the database. It is
// called when a download is created, reaches a terminal state or is removed.
func saveDownloadHistory() {
	// Loading is what turns persistence on. That keeps unit tests, which never
	// load, from writing to the real database.
	if !downloadHistoryLoaded {
		return
	}

	// Serialise the whole snapshot and the write together. Two downloads can
	// finish at the same moment, and without this the slower writer could put
	// back a list that is missing the other download's final state.
	downloadPersistMu.Lock()
	defer downloadPersistMu.Unlock()

	entries := currentDownloadSnapshots()
	entries = trimDownloadHistory(entries)
	if err := downloadHistoryStore.save(entries); err != nil {
		log.WithField("task", "download").Warnf("Could not save download history: %s", err)
	}
}

// currentDownloadSnapshots returns every tracked download without holding the
// download lock while copying each one.
func currentDownloadSnapshots() []Download {
	downloads.mu.Lock()
	states := make([]*downloadState, 0, len(downloads.downloads))
	for _, state := range downloads.downloads {
		states = append(states, state)
	}
	downloads.mu.Unlock()

	out := make([]Download, 0, len(states))
	for _, state := range states {
		out = append(out, state.pub())
	}
	return out
}

// trimDownloadHistory keeps the newest entries and caps the list. Removing an
// entry from the list is explicit, so dropping old ones is only a safety net
// for a very long-lived installation.
func trimDownloadHistory(entries []Download) []Download {
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].StartedAt.Equal(entries[j].StartedAt) {
			return entries[i].ID < entries[j].ID
		}
		return entries[i].StartedAt.After(entries[j].StartedAt)
	})
	if len(entries) > downloadHistoryLimit {
		entries = entries[:downloadHistoryLimit]
	}
	return entries
}

func loadDownloadHistoryFromDB() ([]Download, error) {
	db, err := models.GetDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()

	var obj models.KV
	if err := db.Where(&models.KV{Key: downloadHistoryKey}).First(&obj).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	if obj.Value == "" {
		return nil, nil
	}

	var entries []Download
	if err := json.Unmarshal([]byte(obj.Value), &entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func saveDownloadHistoryToDB(entries []Download) error {
	data, err := json.Marshal(entries)
	if err != nil {
		return err
	}

	db, err := models.GetDB()
	if err != nil {
		return err
	}
	defer db.Close()

	obj := models.KV{Key: downloadHistoryKey, Value: string(data)}
	return models.SaveWithRetry(db, &obj)
}
