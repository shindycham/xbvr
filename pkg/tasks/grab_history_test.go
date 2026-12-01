package tasks

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xbapps/xbvr/pkg/config"
	"github.com/xbapps/xbvr/pkg/dlclient"
)

// withFakeGrabHistory replaces the database store with an in-memory one and
// starts from an empty grab map. It returns the slice the save path writes into.
func withFakeGrabHistory(t *testing.T, entries []Grab) *[]Grab {
	t.Helper()

	oldLoad, oldSave := grabHistoryStore.load, grabHistoryStore.save
	oldLoaded := grabHistoryLoaded
	oldLookup := lookupFileMapping

	grabStore.mu.Lock()
	oldGrabs := grabStore.grabs
	grabStore.grabs = map[string]*grabState{}
	grabStore.mu.Unlock()
	grabHistoryLoaded = false

	var saved []Grab
	grabHistoryStore.load = func() ([]Grab, error) {
		return entries, nil
	}
	grabHistoryStore.save = func(in []Grab) error {
		saved = append([]Grab(nil), in...)
		return nil
	}

	lookupFileMapping = func(string) MappingInfo {
		return MappingInfo{Status: MappingStatusUnmapped, Error: "no library in tests"}
	}

	t.Cleanup(func() {
		lookupFileMapping = oldLookup
		grabHistoryStore.load = oldLoad
		grabHistoryStore.save = oldSave
		grabStore.mu.Lock()
		grabStore.grabs = oldGrabs
		grabStore.mu.Unlock()
		grabHistoryLoaded = oldLoaded
	})

	return &saved
}

func TestLoadGrabHistoryRestoresActiveAndFinished(t *testing.T) {
	started := time.Now().Add(-time.Hour)
	entries := []Grab{
		{
			ID:           "nzb:7:ref",
			ReleaseTitle: "finished release",
			Status:       GrabStatusCompleted,
			StartedAt:    started,
			FinishedAt:   started.Add(time.Minute),
			Total:        100,
			Progress:     100,
		},
		{
			ID:           "nzb:8:ref",
			ReleaseTitle: "still downloading",
			Status:       GrabStatusDownloading,
			JobID:        "nzo-8",
			StartedAt:    started,
			Downloaded:   40,
			Total:        100,
			Speed:        1234,
			ETA:          60,
		},
		{
			ID:           "nzb:9:ref",
			ReleaseTitle: "half imported",
			Status:       GrabStatusImporting,
			StartedAt:    started,
		},
	}
	saved := withFakeGrabHistory(t, entries)

	LoadGrabHistory()

	got := GetGrabs()
	if len(got) != 3 {
		t.Fatalf("got %d grabs after restore, want 3", len(got))
	}
	byID := map[string]Grab{}
	for _, g := range got {
		byID[g.ID] = g
	}

	if g := byID["nzb:7:ref"]; g.Status != GrabStatusCompleted {
		t.Errorf("finished grab status = %q, want %q", g.Status, GrabStatusCompleted)
	}
	if g := byID["nzb:7:ref"]; g.Total != 100 {
		t.Errorf("finished grab lost its size: %+v", g)
	}

	// A running grab must stay active: the poller will refresh it from the
	// client, which may still be downloading the job.
	active := byID["nzb:8:ref"]
	if active.Status != GrabStatusDownloading {
		t.Errorf("active grab status = %q, want %q", active.Status, GrabStatusDownloading)
	}
	if active.JobID != "nzo-8" {
		t.Errorf("active grab lost its job id: %q", active.JobID)
	}
	if active.Downloaded != 40 {
		t.Errorf("active grab lost its progress: %+v", active)
	}
	if active.Speed != 0 || active.ETA != 0 {
		t.Errorf("stale speed/ETA survived the restart: %+v", active)
	}

	interrupted := byID["nzb:9:ref"]
	if interrupted.Status != GrabStatusFailed {
		t.Errorf("interrupted import status = %q, want %q", interrupted.Status, GrabStatusFailed)
	}
	if !strings.Contains(interrupted.Error, "interrupted") {
		t.Errorf("interrupted import error = %q", interrupted.Error)
	}

	if len(*saved) != 3 {
		t.Fatalf("wrote %d entries after restoring, want 3", len(*saved))
	}
}

func TestLoadGrabHistoryWithoutEntries(t *testing.T) {
	saved := withFakeGrabHistory(t, nil)

	LoadGrabHistory()

	if got := GetGrabs(); len(got) != 0 {
		t.Fatalf("got %d grabs from an empty history", len(got))
	}
	if len(*saved) != 0 {
		t.Fatalf("wrote %d entries for an empty history", len(*saved))
	}
}

func TestTrimGrabHistoryKeepsNewestAndCaps(t *testing.T) {
	now := time.Now()
	entries := make([]Grab, grabHistoryLimit+5)
	for i := range entries {
		entries[i] = Grab{
			ID:        fmt.Sprintf("grab-%03d", i),
			StartedAt: now.Add(time.Duration(i) * time.Second),
		}
	}

	got := trimGrabHistory(entries)
	if len(got) != grabHistoryLimit {
		t.Fatalf("trimmed to %d entries, want %d", len(got), grabHistoryLimit)
	}
	newest := fmt.Sprintf("grab-%03d", grabHistoryLimit+4)
	if got[0].ID != newest {
		t.Errorf("newest entry = %q, want %q", got[0].ID, newest)
	}
	if got[len(got)-1].ID != "grab-005" {
		t.Errorf("oldest kept entry = %q, want grab-005", got[len(got)-1].ID)
	}
}

func TestRemoveGrabDropsPersistedEntry(t *testing.T) {
	saved := withFakeGrabHistory(t, nil)
	LoadGrabHistory()

	grabStore.mu.Lock()
	grabStore.grabs["nzb:7:ref"] = &grabState{snapshot: Grab{
		ID:        "nzb:7:ref",
		Status:    GrabStatusCompleted,
		StartedAt: time.Now(),
	}}
	grabStore.mu.Unlock()

	RemoveGrab("nzb:7:ref")

	if got := GetGrabs(); len(got) != 0 {
		t.Fatalf("grab still in memory after removal: %+v", got)
	}
	if len(*saved) != 0 {
		t.Fatalf("removed grab was still persisted: %+v", *saved)
	}
}

func TestRemoveActiveGrabKeepsIt(t *testing.T) {
	saved := withFakeGrabHistory(t, nil)
	LoadGrabHistory()

	grabStore.mu.Lock()
	grabStore.grabs["nzb:7:ref"] = &grabState{snapshot: Grab{
		ID:        "nzb:7:ref",
		Status:    GrabStatusDownloading,
		StartedAt: time.Now(),
	}}
	grabStore.mu.Unlock()

	RemoveGrab("nzb:7:ref")

	if got := GetGrabs(); len(got) != 1 {
		t.Fatalf("active grab was removed from memory")
	}
	if len(*saved) != 0 {
		t.Fatalf("removing an active grab should not have persisted anything: %+v", *saved)
	}
}

// trackGrabForTest inserts a grab directly, so a test can drive PollGrabs
// without StartSceneGrab starting the background poller.
func trackGrabForTest(id, ref, jobID, release string) {
	grabStore.mu.Lock()
	grabStore.grabs[id] = &grabState{snapshot: Grab{
		ID:           id,
		Ref:          ref,
		JobID:        jobID,
		ClientID:     "qb-1",
		ReleaseTitle: release,
		Title:        release,
		Status:       GrabStatusQueued,
		StartedAt:    time.Now(),
	}}
	grabStore.mu.Unlock()
}

func TestPollGrabsMatchesJobByIdWithoutRef(t *testing.T) {
	withGrabConfig(t, grabConfig())

	stub := &stubClient{cfg: dlclient.Config{ID: "qb-1", Kind: "torrent"}}
	useClient(t, stub)
	trackGrabForTest("grab-1", "xbvr-7-1", "abc123", "original name")

	// The client cannot return the ref and reports a different name, so only
	// the saved job id links the two.
	stub.jobs = []dlclient.Job{{
		ID: "abc123", Name: "renamed by the client",
		State: dlclient.StateDownloading, Progress: 55, Downloaded: 55, Total: 100,
	}}
	PollGrabs()

	state := grabByID(t, "grab-1")
	if state.Status != GrabStatusDownloading || state.Progress != 55 {
		t.Fatalf("grab was not matched by job id: %+v", state)
	}
}

func TestPollGrabsFailsWhenJobDisappears(t *testing.T) {
	withGrabConfig(t, grabConfig())

	stub := &stubClient{cfg: dlclient.Config{ID: "qb-1", Kind: "torrent"}}
	useClient(t, stub)
	trackGrabForTest("grab-1", "xbvr-7-1", "abc123", "x")

	// The job was removed from the client while xbvr was not looking.
	stub.jobs = nil
	for i := 0; i < grabMissingPollLimit; i++ {
		PollGrabs()
	}

	state := grabByID(t, "grab-1")
	if state.Status != GrabStatusFailed {
		t.Fatalf("status = %q, want failed after %d missing polls", state.Status, grabMissingPollLimit)
	}
	if !strings.Contains(state.Error, "no longer reports") {
		t.Errorf("error = %q, want it to mention the missing job", state.Error)
	}
}

func TestPollGrabsToleratesMissingJobBeforeLimit(t *testing.T) {
	withGrabConfig(t, grabConfig())

	stub := &stubClient{cfg: dlclient.Config{ID: "qb-1", Kind: "torrent"}}
	useClient(t, stub)
	trackGrabForTest("grab-1", "xbvr-7-1", "abc123", "x")

	stub.jobs = nil
	for i := 0; i < grabMissingPollLimit-1; i++ {
		PollGrabs()
	}

	if state := grabByID(t, "grab-1"); state.Status == GrabStatusFailed {
		t.Fatalf("grab failed after only %d missing polls", grabMissingPollLimit-1)
	}
}

// TestGrabSurvivesRestartAndIsImported covers the case SABnzbd and NZBGet hit:
// the client cannot return xbvr's ref, so the grab is only findable through the
// job id saved before the restart.
func TestGrabSurvivesRestartAndIsImported(t *testing.T) {
	savePath, feature := completedDownload(t)
	importDir := filepath.Join(t.TempDir(), "library")

	withGrabConfig(t, grabConfig(func() {
		config.Config.TorrentNZB.ImportDir = importDir
	}))
	saved := withFakeGrabHistory(t, nil)
	LoadGrabHistory()

	trackGrabForTest("grab-1", "xbvr-7-1", "abc123", testReleaseTitle)
	saveGrabHistory()
	if len(*saved) != 1 {
		t.Fatalf("persisted %d grabs, want 1", len(*saved))
	}
	persisted := append([]Grab(nil), (*saved)...)

	// Restart: memory is empty and only the database row is left.
	grabStore.mu.Lock()
	grabStore.grabs = map[string]*grabState{}
	grabStore.mu.Unlock()
	grabHistoryLoaded = false
	grabHistoryStore.load = func() ([]Grab, error) {
		return persisted, nil
	}
	LoadGrabHistory()

	stub := &stubClient{cfg: dlclient.Config{ID: "qb-1", Kind: "torrent"}}
	useClient(t, stub)
	noRescan(t)

	// A SABnzbd-style job: no ref, and the client renamed it.
	stub.jobs = []dlclient.Job{{
		ID: "abc123", Name: "renamed by the client",
		State: dlclient.StateCompleted, Progress: 100,
		SavePath: savePath, ContentPath: feature,
	}}
	PollGrabs()

	state := grabByID(t, "grab-1")
	if state.Status != GrabStatusCompleted {
		t.Fatalf("status = %q, want completed (%s)", state.Status, state.Error)
	}
	want := filepath.Join(importDir, filepath.Base(feature))
	if state.Destination != want {
		t.Errorf("destination = %q, want %q", state.Destination, want)
	}
}
