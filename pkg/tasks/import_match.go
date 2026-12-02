package tasks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jinzhu/gorm"

	"github.com/xbapps/xbvr/pkg/models"
)

// attachFileToScene is a seam so tests can avoid the library database.
var attachFileToScene = attachImportedFileToScene

// attachScriptToScene is the same seam for script files.
var attachScriptToScene = attachImportedScriptToScene

// attachImportedFileToScene attaches a file xbvr just downloaded or imported to
// the scene the user picked. The generic rescan tries to identify a scene from
// the filename or release name, but a grab already knows the scene: the user
// selected it before searching. Using that id makes the scene available even
// when the release-name matcher does not recognise the release.
func attachImportedFileToScene(destination string, sceneDBID uint) error {
	destination = strings.TrimSpace(destination)
	if destination == "" || sceneDBID == 0 {
		return nil
	}

	db, err := models.GetDB()
	if err != nil {
		return err
	}
	defer db.Close()

	return attachFileToSceneWithDB(db, destination, sceneDBID)
}

// attachImportedScriptToScene attaches a script file the same way, as type
// "script" so the player and heatmap pick it up.
func attachImportedScriptToScene(destination string, sceneDBID uint) error {
	destination = strings.TrimSpace(destination)
	if destination == "" || sceneDBID == 0 {
		return nil
	}

	db, err := models.GetDB()
	if err != nil {
		return err
	}
	defer db.Close()

	return attachFileWithDB(db, destination, sceneDBID, "script")
}

// attachFileToSceneWithDB is the testable form of attachImportedFileToScene.
func attachFileToSceneWithDB(db *gorm.DB, destination string, sceneDBID uint) error {
	return attachFileWithDB(db, destination, sceneDBID, "video")
}

func attachFileWithDB(db *gorm.DB, destination string, sceneDBID uint, fileType string) error {
	if sceneDBID == 0 {
		return nil
	}
	destination = strings.TrimSpace(destination)
	if destination == "" {
		return fmt.Errorf("no destination file was recorded")
	}
	if _, err := os.Stat(destination); err != nil {
		return fmt.Errorf("the imported file is no longer there: %w", err)
	}

	var scene models.Scene
	if err := db.First(&scene, sceneDBID).Error; err != nil {
		return fmt.Errorf("scene %d no longer exists: %w", sceneDBID, err)
	}

	file, ok := findFileRow(db, destination)
	if !ok {
		volume, inside := volumeContainingPath(db, destination)
		if !inside {
			return fmt.Errorf("the imported file %q is outside the configured storage folders", filepath.Base(destination))
		}
		var err error
		file, err = findOrCreateFile(db, destination, fileType, volume.ID)
		if err != nil {
			return err
		}
	}
	if file.VolumeID == 0 {
		if volume, inside := volumeContainingPath(db, destination); inside {
			file.VolumeID = volume.ID
		}
	}

	if file.SceneID != 0 && file.SceneID != scene.ID {
		return fmt.Errorf("the imported file is already attached to another scene")
	}
	file.SceneID = scene.ID
	if err := models.SaveWithRetry(db, &file); err != nil {
		return err
	}

	// Record the release filename on the scene, so later rescans keep matching
	// this file exactly even if the release-name matcher changes.
	var names []string
	if scene.FilenamesArr != "" {
		_ = json.Unmarshal([]byte(scene.FilenamesArr), &names)
	}
	known := false
	for _, name := range names {
		if name == file.Filename {
			known = true
			break
		}
	}
	if !known {
		names = append(names, file.Filename)
		if encoded, err := json.Marshal(names); err == nil {
			scene.FilenamesArr = string(encoded)
			if err := models.SaveWithRetry(db, &scene); err != nil {
				return err
			}
			addMatchAction(scene.SceneID, "match", "filenames_arr", scene.FilenamesArr)
		}
	}

	refreshSceneStatus(&scene)
	return nil
}
