package tasks

import (
	"path/filepath"
	"testing"
	"time"
)

func waitForMapping(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("mapping status did not update in time")
}

func TestLoadDownloadHistoryBackfillsMapping(t *testing.T) {
	saved := withFakeDownloadHistory(t, []Download{{
		ID:          "slr:1:2160p:h264",
		Status:      DownloadStatusCompleted,
		StartedAt:   time.Now().Add(-time.Hour),
		Destination: "/library/scene.mp4",
	}})
	lookupFileMapping = func(destination string) MappingInfo {
		if destination != "/library/scene.mp4" {
			t.Errorf("lookup got destination %q", destination)
		}
		return MappingInfo{
			Status:     MappingStatusMapped,
			SceneID:    "vrbangers-1",
			SceneTitle: "Mapped scene",
		}
	}

	LoadDownloadHistory()

	got := GetDownloads()
	if len(got) != 1 {
		t.Fatalf("got %d downloads, want 1", len(got))
	}
	if got[0].Mapping.Status != MappingStatusMapped {
		t.Fatalf("mapping status = %q, want mapped", got[0].Mapping.Status)
	}
	if got[0].Mapping.SceneTitle != "Mapped scene" {
		t.Errorf("mapping scene title = %q", got[0].Mapping.SceneTitle)
	}
	if len(*saved) != 1 || (*saved)[0].Mapping.Status != MappingStatusMapped {
		t.Fatalf("backfilled mapping was not persisted: %+v", *saved)
	}
}

func TestLoadGrabHistoryBackfillsMapping(t *testing.T) {
	saved := withFakeGrabHistory(t, []Grab{{
		ID:          "nzb:7:ref",
		Status:      GrabStatusCompleted,
		StartedAt:   time.Now().Add(-time.Hour),
		Destination: "/library/release.mp4",
	}})
	lookupFileMapping = func(destination string) MappingInfo {
		return MappingInfo{
			Status:     MappingStatusUnmapped,
			Error:      "no scene matched this file",
			SceneTitle: "",
		}
	}

	LoadGrabHistory()

	got := GetGrabs()
	if len(got) != 1 {
		t.Fatalf("got %d grabs, want 1", len(got))
	}
	if got[0].Mapping.Status != MappingStatusUnmapped {
		t.Fatalf("mapping status = %q, want unmapped", got[0].Mapping.Status)
	}
	if len(*saved) != 1 {
		t.Fatalf("backfilled mapping was not persisted: %+v", *saved)
	}
}

func TestRemapDownloadRunsInBackground(t *testing.T) {
	withFakeDownloadHistory(t, nil)
	LoadDownloadHistory()

	downloads.mu.Lock()
	downloads.downloads["slr:1:2160p:h264"] = &downloadState{snapshot: Download{
		ID:          "slr:1:2160p:h264",
		Status:      DownloadStatusCompleted,
		StartedAt:   time.Now(),
		SceneDBID:   41,
		Destination: "/library/scene.mp4",
	}}
	downloads.mu.Unlock()

	done := make(chan string, 1)
	oldRemap := remapDestination
	remapDestination = func(destination string) MappingInfo {
		done <- destination
		return MappingInfo{
			Status:     MappingStatusMapped,
			SceneID:    "vrbangers-1",
			SceneTitle: "Mapped scene",
		}
	}
	t.Cleanup(func() { remapDestination = oldRemap })

	// The remap goroutine writes the history after publishing the result.
	// Wait for both writes, otherwise the test cleanup can restore the store
	// while the goroutine is still using it.
	attached := make(chan uint, 1)
	oldAttach := attachFileToScene
	attachFileToScene = func(_ string, sceneDBID uint) error {
		attached <- sceneDBID
		return nil
	}
	t.Cleanup(func() { attachFileToScene = oldAttach })

	saves := make(chan struct{}, 4)
	oldSave := downloadHistoryStore.save
	downloadHistoryStore.save = func(in []Download) error {
		err := oldSave(in)
		saves <- struct{}{}
		return err
	}
	t.Cleanup(func() { downloadHistoryStore.save = oldSave })

	snap, err := RemapDownload("slr:1:2160p:h264")
	if err != nil {
		t.Fatalf("RemapDownload: %s", err)
	}
	if snap.Mapping.Status != MappingStatusChecking {
		t.Fatalf("returned status = %q, want checking", snap.Mapping.Status)
	}
	if scene := <-attached; scene != 41 {
		t.Errorf("attached scene = %d, want 41", scene)
	}
	if destination := <-done; destination != "/library/scene.mp4" {
		t.Errorf("remap got destination %q", destination)
	}
	<-saves // checking status
	<-saves // final mapping

	waitForMapping(t, func() bool {
		return GetDownloads()[0].Mapping.Status == MappingStatusMapped
	})
}

func TestRemapGrabRunsInBackground(t *testing.T) {
	withFakeGrabHistory(t, nil)
	LoadGrabHistory()

	grabStore.mu.Lock()
	grabStore.grabs["nzb:7:ref"] = &grabState{snapshot: Grab{
		ID:          "nzb:7:ref",
		Status:      GrabStatusCompleted,
		StartedAt:   time.Now(),
		SceneDBID:   42,
		Destination: "/library/release.mp4",
	}}
	grabStore.mu.Unlock()

	done := make(chan string, 1)
	oldRemap := remapDestination
	remapDestination = func(destination string) MappingInfo {
		done <- destination
		return MappingInfo{
			Status:   MappingStatusUnmapped,
			Error:    "no scene matched",
			FilePath: "/library/moved.mp4",
		}
	}
	t.Cleanup(func() { remapDestination = oldRemap })

	attached := make(chan uint, 1)
	oldAttach := attachFileToScene
	attachFileToScene = func(_ string, sceneDBID uint) error {
		attached <- sceneDBID
		return nil
	}
	t.Cleanup(func() { attachFileToScene = oldAttach })

	saves := make(chan struct{}, 4)
	oldSave := grabHistoryStore.save
	grabHistoryStore.save = func(in []Grab) error {
		err := oldSave(in)
		saves <- struct{}{}
		return err
	}
	t.Cleanup(func() { grabHistoryStore.save = oldSave })

	snap, err := RemapGrab("nzb:7:ref")
	if err != nil {
		t.Fatalf("RemapGrab: %s", err)
	}
	if snap.Mapping.Status != MappingStatusChecking {
		t.Fatalf("returned status = %q, want checking", snap.Mapping.Status)
	}
	if scene := <-attached; scene != 42 {
		t.Errorf("attached scene = %d, want 42", scene)
	}
	if destination := <-done; destination != "/library/release.mp4" {
		t.Errorf("remap got destination %q", destination)
	}
	<-saves // checking status
	<-saves // final mapping

	waitForMapping(t, func() bool {
		return GetGrabs()[0].Mapping.Status == MappingStatusUnmapped
	})
	if destination := GetGrabs()[0].Destination; destination != "/library/moved.mp4" {
		t.Errorf("destination = %q, want the resolved library path", destination)
	}
}

func TestRemapRejectsUnfinishedEntries(t *testing.T) {
	withFakeDownloadHistory(t, nil)
	LoadDownloadHistory()

	downloads.mu.Lock()
	downloads.downloads["slr:1:2160p:h264"] = &downloadState{snapshot: Download{
		ID:        "slr:1:2160p:h264",
		Status:    DownloadStatusDownloading,
		StartedAt: time.Now(),
	}}
	downloads.mu.Unlock()

	if _, err := RemapDownload("slr:1:2160p:h264"); err == nil {
		t.Fatal("RemapDownload accepted a download that is still running")
	}
}

func TestPathWithin(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "mnt", "library")
	cases := []struct {
		path string
		want bool
	}{
		{filepath.Join(root, "a", "b.mp4"), true},
		{filepath.Join(root, "b.mp4"), true},
		{filepath.Join(string(filepath.Separator), "mnt", "library2", "b.mp4"), false},
		{filepath.Join(string(filepath.Separator), "other", "b.mp4"), false},
	}
	for _, c := range cases {
		if got := pathWithin(root, c.path); got != c.want {
			t.Errorf("pathWithin(%q, %q) = %v, want %v", root, c.path, got, c.want)
		}
	}
}
