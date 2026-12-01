package tasks

import (
	"fmt"
	"testing"
	"time"
)

// withFakeDownloadHistory replaces the database store with an in-memory one and
// starts from an empty download map. It returns the slice the save path writes
// into, which lets a test assert what would have survived a restart.
func withFakeDownloadHistory(t *testing.T, entries []Download) *[]Download {
	t.Helper()

	oldLoad, oldSave := downloadHistoryStore.load, downloadHistoryStore.save
	oldLoaded := downloadHistoryLoaded
	oldLookup := lookupFileMapping

	downloads.mu.Lock()
	oldDownloads := downloads.downloads
	downloads.downloads = map[string]*downloadState{}
	downloads.mu.Unlock()
	downloadHistoryLoaded = false

	var saved []Download
	downloadHistoryStore.load = func() ([]Download, error) {
		return entries, nil
	}
	downloadHistoryStore.save = func(in []Download) error {
		saved = append([]Download(nil), in...)
		return nil
	}

	lookupFileMapping = func(string) MappingInfo {
		return MappingInfo{Status: MappingStatusUnmapped, Error: "no library in tests"}
	}

	t.Cleanup(func() {
		lookupFileMapping = oldLookup
		downloadHistoryStore.load = oldLoad
		downloadHistoryStore.save = oldSave
		downloads.mu.Lock()
		downloads.downloads = oldDownloads
		downloads.mu.Unlock()
		downloadHistoryLoaded = oldLoaded
	})

	return &saved
}

func TestLoadDownloadHistoryRestoresFinishedAndFlagsInterrupted(t *testing.T) {
	started := time.Now().Add(-time.Hour)
	entries := []Download{
		{
			ID:         "slr:1:2160p:h264",
			Provider:   "slr",
			Title:      "finished",
			Status:     DownloadStatusCompleted,
			StartedAt:  started,
			FinishedAt: started.Add(time.Minute),
			Downloaded: 100,
			Total:      100,
			Progress:   100,
		},
		{
			ID:         "vrsmash:2:2160p:h264",
			Provider:   "vrsmash",
			Title:      "still running when stopped",
			Status:     DownloadStatusDownloading,
			StartedAt:  started,
			Downloaded: 50,
			Total:      100,
		},
	}
	saved := withFakeDownloadHistory(t, entries)

	LoadDownloadHistory()

	got := GetDownloads()
	if len(got) != 2 {
		t.Fatalf("got %d downloads after restore, want 2", len(got))
	}

	byID := map[string]Download{}
	for _, d := range got {
		byID[d.ID] = d
	}

	finished := byID["slr:1:2160p:h264"]
	if finished.Status != DownloadStatusCompleted {
		t.Errorf("finished download status = %q, want %q", finished.Status, DownloadStatusCompleted)
	}
	if finished.Downloaded != 100 || finished.Total != 100 {
		t.Errorf("finished download lost its byte counts: %+v", finished)
	}

	interrupted := byID["vrsmash:2:2160p:h264"]
	if interrupted.Status != DownloadStatusFailed {
		t.Errorf("interrupted download status = %q, want %q", interrupted.Status, DownloadStatusFailed)
	}
	if interrupted.Error == "" {
		t.Error("interrupted download has no error explaining the restart")
	}
	if interrupted.FinishedAt.IsZero() {
		t.Error("interrupted download has no finish time")
	}
	if interrupted.Downloaded != 50 {
		t.Errorf("interrupted download lost its progress: got %d bytes", interrupted.Downloaded)
	}

	// The corrected status must be written back, otherwise every start reports
	// the same download as interrupted again.
	if len(*saved) != 2 {
		t.Fatalf("wrote %d entries after restoring, want 2", len(*saved))
	}
	for _, d := range *saved {
		if isActiveStatus(d.Status) {
			t.Errorf("persisted entry %s is still active with status %q", d.ID, d.Status)
		}
	}
}

func TestLoadDownloadHistoryWithoutEntries(t *testing.T) {
	saved := withFakeDownloadHistory(t, nil)

	LoadDownloadHistory()

	if got := GetDownloads(); len(got) != 0 {
		t.Fatalf("got %d downloads from an empty history", len(got))
	}
	if len(*saved) != 0 {
		t.Fatalf("wrote %d entries for an empty history", len(*saved))
	}
}

func TestTrimDownloadHistoryKeepsNewestAndCaps(t *testing.T) {
	now := time.Now()
	entries := make([]Download, downloadHistoryLimit+5)
	for i := range entries {
		entries[i] = Download{
			ID:        fmt.Sprintf("download-%03d", i),
			StartedAt: now.Add(time.Duration(i) * time.Second),
		}
	}

	got := trimDownloadHistory(entries)
	if len(got) != downloadHistoryLimit {
		t.Fatalf("trimmed to %d entries, want %d", len(got), downloadHistoryLimit)
	}
	newest := fmt.Sprintf("download-%03d", downloadHistoryLimit+4)
	if got[0].ID != newest {
		t.Errorf("newest entry = %q, want %q", got[0].ID, newest)
	}
	if got[len(got)-1].ID != "download-005" {
		t.Errorf("oldest kept entry = %q, want download-005", got[len(got)-1].ID)
	}
}

func TestRemoveDownloadDropsPersistedEntry(t *testing.T) {
	saved := withFakeDownloadHistory(t, nil)
	LoadDownloadHistory()

	downloads.mu.Lock()
	downloads.downloads["slr:1:2160p:h264"] = &downloadState{snapshot: Download{
		ID:        "slr:1:2160p:h264",
		Status:    DownloadStatusCompleted,
		StartedAt: time.Now(),
	}}
	downloads.mu.Unlock()

	RemoveDownload("slr:1:2160p:h264")

	if got := GetDownloads(); len(got) != 0 {
		t.Fatalf("download still in memory after removal: %+v", got)
	}
	if len(*saved) != 0 {
		t.Fatalf("removed download was still persisted: %+v", *saved)
	}
}

func TestRemoveActiveDownloadKeepsIt(t *testing.T) {
	saved := withFakeDownloadHistory(t, nil)
	LoadDownloadHistory()

	downloads.mu.Lock()
	downloads.downloads["slr:1:2160p:h264"] = &downloadState{snapshot: Download{
		ID:        "slr:1:2160p:h264",
		Status:    DownloadStatusDownloading,
		StartedAt: time.Now(),
	}}
	downloads.mu.Unlock()

	RemoveDownload("slr:1:2160p:h264")

	if got := GetDownloads(); len(got) != 1 {
		t.Fatalf("active download was removed from memory")
	}
	if len(*saved) != 0 {
		t.Fatalf("removing an active download should not have persisted anything: %+v", *saved)
	}
}
