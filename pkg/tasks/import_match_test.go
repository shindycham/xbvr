package tasks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xbapps/xbvr/pkg/models"
)

func makeImportedFile(t *testing.T) (dir, name, fullPath string) {
	t.Helper()
	dir = t.TempDir()
	name = "release.mp4"
	fullPath = filepath.Join(dir, name)
	if err := os.WriteFile(fullPath, []byte("video"), 0o644); err != nil {
		t.Fatalf("writing test file: %v", err)
	}
	return dir, name, fullPath
}

func TestAttachImportedFileToKnownScene(t *testing.T) {
	db := openMatchingTestDB(t)
	dir, name, fullPath := makeImportedFile(t)

	scene := models.Scene{SceneID: "vrbangers-1", Title: "Known Scene", IsAvailable: true}
	if err := db.Create(&scene).Error; err != nil {
		t.Fatalf("creating scene: %v", err)
	}
	file := models.File{Path: dir, Filename: name, Type: "video", VolumeID: 1}
	if err := db.Create(&file).Error; err != nil {
		t.Fatalf("creating file: %v", err)
	}

	oldRefresh := refreshSceneStatus
	refreshSceneStatus = func(*models.Scene) {}
	t.Cleanup(func() { refreshSceneStatus = oldRefresh })
	oldAction := addMatchAction
	addMatchAction = func(string, string, string, string) {}
	t.Cleanup(func() { addMatchAction = oldAction })

	if err := attachFileToSceneWithDB(db, fullPath, scene.ID); err != nil {
		t.Fatalf("attachFileToSceneWithDB: %s", err)
	}

	var saved models.File
	if err := db.First(&saved, file.ID).Error; err != nil {
		t.Fatalf("reloading file: %v", err)
	}
	if saved.SceneID != scene.ID {
		t.Fatalf("file scene id = %d, want %d", saved.SceneID, scene.ID)
	}

	var savedScene models.Scene
	if err := db.First(&savedScene, scene.ID).Error; err != nil {
		t.Fatalf("reloading scene: %v", err)
	}
	if !strings.Contains(savedScene.FilenamesArr, name) {
		t.Errorf("scene filenames_arr = %q, want it to contain %q", savedScene.FilenamesArr, name)
	}
}

func TestAttachImportedFileDoesNotStealAnotherScene(t *testing.T) {
	db := openMatchingTestDB(t)
	dir, name, fullPath := makeImportedFile(t)

	scene := models.Scene{SceneID: "vrbangers-1", Title: "New Scene"}
	other := models.Scene{SceneID: "vrbangers-2", Title: "Other Scene"}
	if err := db.Create(&scene).Error; err != nil {
		t.Fatalf("creating scene: %v", err)
	}
	if err := db.Create(&other).Error; err != nil {
		t.Fatalf("creating other scene: %v", err)
	}
	file := models.File{Path: dir, Filename: name, Type: "video", VolumeID: 1, SceneID: other.ID}
	if err := db.Create(&file).Error; err != nil {
		t.Fatalf("creating file: %v", err)
	}

	if err := attachFileToSceneWithDB(db, fullPath, scene.ID); err == nil {
		t.Fatal("attached a file that already belongs to another scene")
	}

	var saved models.File
	if err := db.First(&saved, file.ID).Error; err != nil {
		t.Fatalf("reloading file: %v", err)
	}
	if saved.SceneID != other.ID {
		t.Errorf("file scene id = %d, want the original scene %d", saved.SceneID, other.ID)
	}
}
