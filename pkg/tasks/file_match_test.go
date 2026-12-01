package tasks

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jinzhu/gorm"

	"github.com/xbapps/xbvr/pkg/models"
)

func openMatchingTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	db, err := gorm.Open("sqlite3", filepath.Join(t.TempDir(), "matching.db"))
	if err != nil {
		t.Fatalf("opening test database: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	if err := db.AutoMigrate(&models.File{}, &models.Scene{}, &models.Actor{}, &models.Tag{}).Error; err != nil {
		t.Fatalf("migrating test database: %v", err)
	}
	return db
}

func TestMatchFileByFilenameAttachesRecordedFilename(t *testing.T) {
	db := openMatchingTestDB(t)

	names, _ := json.Marshal([]string{"Scene.File.Name.mp4"})
	scene := models.Scene{SceneID: "vrbangers-1", Title: "Scene", FilenamesArr: string(names)}
	if err := db.Create(&scene).Error; err != nil {
		t.Fatalf("creating scene: %v", err)
	}

	file := models.File{Path: "/library", Filename: "Scene.File.Name.mp4", Type: "video"}
	if err := db.Create(&file).Error; err != nil {
		t.Fatalf("creating file: %v", err)
	}

	oldRefresh := refreshSceneStatus
	refreshSceneStatus = func(*models.Scene) {}
	t.Cleanup(func() { refreshSceneStatus = oldRefresh })

	tlog := log.WithField("task", "test")
	if !matchFileByFilename(db, &file, tlog) {
		t.Fatal("matchFileByFilename did not match the recorded filename")
	}
	if file.SceneID != scene.ID {
		t.Fatalf("file scene id = %d, want %d", file.SceneID, scene.ID)
	}

	var saved models.File
	if err := db.First(&saved, file.ID).Error; err != nil {
		t.Fatalf("reloading file: %v", err)
	}
	if saved.SceneID != scene.ID {
		t.Errorf("saved file scene id = %d, want %d", saved.SceneID, scene.ID)
	}
}

func TestMatchFileByFilenameLeavesUnknownFileAlone(t *testing.T) {
	db := openMatchingTestDB(t)

	file := models.File{Path: "/library", Filename: "unknown.release.mp4", Type: "video"}
	if err := db.Create(&file).Error; err != nil {
		t.Fatalf("creating file: %v", err)
	}

	if matchFileByFilename(db, &file, log.WithField("task", "test")) {
		t.Fatal("matched a file without a scene")
	}
	if file.SceneID != 0 {
		t.Fatalf("file scene id = %d, want 0", file.SceneID)
	}
}

func TestMappingForFileReportsMappedScene(t *testing.T) {
	db := openMatchingTestDB(t)

	scene := models.Scene{SceneID: "vrbangers-1", Title: "Mapped Scene", IsAvailable: true}
	if err := db.Create(&scene).Error; err != nil {
		t.Fatalf("creating scene: %v", err)
	}
	file := models.File{Path: "/library", Filename: "scene.mp4", Type: "video", SceneID: scene.ID}
	if err := db.Create(&file).Error; err != nil {
		t.Fatalf("creating file: %v", err)
	}

	info := mappingForFile(db, file, time.Now())
	if info.Status != MappingStatusMapped {
		t.Fatalf("status = %q, want mapped", info.Status)
	}
	if info.SceneID != "vrbangers-1" || info.SceneTitle != "Mapped Scene" {
		t.Errorf("scene info = %+v", info)
	}
	if !info.SceneAvailable {
		t.Errorf("scene availability = false, want true")
	}
	if info.Error != "" {
		t.Errorf("unexpected mapping error: %s", info.Error)
	}
}

func TestMappingForFileWarnsWhenSceneIsUnavailable(t *testing.T) {
	db := openMatchingTestDB(t)

	scene := models.Scene{SceneID: "vrbangers-1", Title: "Mapped Scene"}
	if err := db.Create(&scene).Error; err != nil {
		t.Fatalf("creating scene: %v", err)
	}
	file := models.File{Path: "/library", Filename: "scene.mp4", Type: "video", SceneID: scene.ID}
	if err := db.Create(&file).Error; err != nil {
		t.Fatalf("creating file: %v", err)
	}

	info := mappingForFile(db, file, time.Now())
	if info.Status != MappingStatusMapped {
		t.Fatalf("status = %q, want mapped", info.Status)
	}
	if info.SceneAvailable {
		t.Error("scene availability = true, want false")
	}
	if info.Error == "" {
		t.Error("unavailable scene did not produce an explanation")
	}
}

func TestMappingForFileReportsUnmatchedFile(t *testing.T) {
	db := openMatchingTestDB(t)

	file := models.File{Path: "/library", Filename: "scene.mp4", Type: "video"}
	if err := db.Create(&file).Error; err != nil {
		t.Fatalf("creating file: %v", err)
	}

	info := mappingForFile(db, file, time.Now())
	if info.Status != MappingStatusUnmapped {
		t.Fatalf("status = %q, want unmapped", info.Status)
	}
	if info.SceneID != "" {
		t.Errorf("unmatched file reported scene %q", info.SceneID)
	}
}

func TestFindFileRowByPath(t *testing.T) {
	db := openMatchingTestDB(t)

	file := models.File{Path: "/library/sub", Filename: "scene.mp4", Type: "video"}
	if err := db.Create(&file).Error; err != nil {
		t.Fatalf("creating file: %v", err)
	}

	found, ok := findFileRow(db, "/library/sub/scene.mp4")
	if !ok {
		t.Fatal("findFileRow did not find the file")
	}
	if found.ID != file.ID {
		t.Errorf("found file id %d, want %d", found.ID, file.ID)
	}
	if _, ok := findFileRow(db, "/library/sub/missing.mp4"); ok {
		t.Error("findFileRow found a file that does not exist")
	}
}

func TestMatchFileByReleaseNameAttachesScene(t *testing.T) {
	db := openMatchingTestDB(t)

	actor := models.Actor{Name: "Jane Doe"}
	if err := db.Create(&actor).Error; err != nil {
		t.Fatalf("creating actor: %v", err)
	}
	scene := models.Scene{
		SceneID:     "vrbangers-123",
		Title:       "Midnight Swim",
		Site:        "VRBangers",
		Studio:      "VRBangers",
		ScraperId:   "vrbangers",
		ReleaseDate: time.Date(2023, time.October, 14, 0, 0, 0, 0, time.UTC),
		Cast:        []models.Actor{actor},
	}
	if err := db.Create(&scene).Error; err != nil {
		t.Fatalf("creating scene: %v", err)
	}

	file := models.File{Path: "/library", Filename: testReleaseTitle + ".mp4", Type: "video"}
	if err := db.Create(&file).Error; err != nil {
		t.Fatalf("creating file: %v", err)
	}

	oldRefresh := refreshSceneStatus
	refreshSceneStatus = func(*models.Scene) {}
	t.Cleanup(func() { refreshSceneStatus = oldRefresh })
	oldAction := addMatchAction
	addMatchAction = func(string, string, string, string) {}
	t.Cleanup(func() { addMatchAction = oldAction })

	tlog := log.WithField("task", "test")
	matched, scrapeSites := matchFileByReleaseName(db, &file, loadSceneStudios(db), releaseMatchOptions(), tlog)
	if !matched {
		t.Fatalf("release name was not matched (scrape sites: %v)", scrapeSites)
	}
	if file.SceneID != scene.ID {
		t.Fatalf("file scene id = %d, want %d", file.SceneID, scene.ID)
	}

	var saved models.File
	if err := db.First(&saved, file.ID).Error; err != nil {
		t.Fatalf("reloading file: %v", err)
	}
	if saved.SceneID != scene.ID {
		t.Errorf("saved file scene id = %d, want %d", saved.SceneID, scene.ID)
	}

	var savedScene models.Scene
	if err := db.First(&savedScene, scene.ID).Error; err != nil {
		t.Fatalf("reloading scene: %v", err)
	}
	if !strings.Contains(savedScene.FilenamesArr, file.Filename) {
		t.Errorf("scene filenames_arr = %q, want it to contain %q", savedScene.FilenamesArr, file.Filename)
	}
}

func TestResolveFileRowFallsBackToUniqueBasename(t *testing.T) {
	db := openMatchingTestDB(t)

	file := models.File{Path: "/library/sub", Filename: "scene.mp4", Type: "video", VolumeID: 1}
	if err := db.Create(&file).Error; err != nil {
		t.Fatalf("creating file: %v", err)
	}

	resolved, ok := resolveFileRow(db, "/old/place/scene.mp4")
	if !ok {
		t.Fatal("resolveFileRow did not find the moved file by basename")
	}
	if resolved.ID != file.ID {
		t.Errorf("resolved file id %d, want %d", resolved.ID, file.ID)
	}
}

func TestResolveFileRowRejectsAmbiguousBasename(t *testing.T) {
	db := openMatchingTestDB(t)

	for _, path := range []string{"/library/a", "/library/b"} {
		file := models.File{Path: path, Filename: "scene.mp4", Type: "video", VolumeID: 1}
		if err := db.Create(&file).Error; err != nil {
			t.Fatalf("creating file: %v", err)
		}
	}

	if _, ok := resolveFileRow(db, "/old/place/scene.mp4"); ok {
		t.Fatal("resolveFileRow matched an ambiguous basename")
	}
}

func TestRemapFileFindsMovedLibraryFile(t *testing.T) {
	db := openMatchingTestDB(t)

	scene := models.Scene{SceneID: "vrbangers-1", Title: "Mapped Scene", IsAvailable: true}
	if err := db.Create(&scene).Error; err != nil {
		t.Fatalf("creating scene: %v", err)
	}
	file := models.File{Path: "/library", Filename: "moved.mp4", Type: "video", SceneID: scene.ID, VolumeID: 1}
	if err := db.Create(&file).Error; err != nil {
		t.Fatalf("creating file: %v", err)
	}

	// The recorded path from the download no longer exists; the file was moved
	// into the library and indexed there.
	info := remapFileWithDB(db, "/old/download/folder/moved.mp4")
	if info.Status != MappingStatusMapped {
		t.Fatalf("status = %q, want mapped (%s)", info.Status, info.Error)
	}
	if info.FilePath != file.GetPath() {
		t.Errorf("file path = %q, want %q", info.FilePath, file.GetPath())
	}
	if info.SceneID != "vrbangers-1" {
		t.Errorf("scene id = %q", info.SceneID)
	}
}

func TestRemapFileExplainsMissingFile(t *testing.T) {
	db := openMatchingTestDB(t)

	info := remapFileWithDB(db, "/old/download/folder/never-indexed.mp4")
	if info.Status != MappingStatusUnmapped {
		t.Fatalf("status = %q, want unmapped", info.Status)
	}
	if !strings.Contains(info.Error, "no longer on disk") {
		t.Errorf("error = %q, want it to mention the missing file", info.Error)
	}
}
