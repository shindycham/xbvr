package tasks

import (
	"bytes"
	"encoding/json"
	"path"
	"strings"

	"github.com/jinzhu/gorm"
	"github.com/sirupsen/logrus"

	"github.com/xbapps/xbvr/pkg/config"
	"github.com/xbapps/xbvr/pkg/models"
	"github.com/xbapps/xbvr/pkg/scrape"
)

// refreshSceneStatus is a seam so the matcher can be tested without the real
// library database; Scene.UpdateStatus reads the common database itself.
var refreshSceneStatus = func(scene *models.Scene) { scene.UpdateStatus() }

// matchFileByFilename attaches one file to a scene when a scraped scene already
// records its filename. It is the filename half of RescanVolumes, extracted so a
// mapping re-check can run it for a single file.
//
// It also covers alternate sources and, when enabled, a StashDB lookup by OS
// hash. The release-name pass is separate and lives in release_match.go.
func matchFileByFilename(db *gorm.DB, file *models.File, tlog *logrus.Entry) bool {
	unescapedFilename := path.Base(file.Filename)
	filename := escapeForJSONMatch(unescapedFilename)
	filename2 := strings.Replace(filename, ".funscript", ".mp4", -1)
	filename3 := strings.Replace(filename, ".hsp", ".mp4", -1)
	filename4 := strings.Replace(filename, ".srt", ".mp4", -1)
	filename5 := strings.Replace(filename, ".cmscript", ".mp4", -1)

	var scenes []models.Scene
	err := db.Where(
		"filenames_arr LIKE ? OR filenames_arr LIKE ? OR filenames_arr LIKE ? OR filenames_arr LIKE ? OR filenames_arr LIKE ?",
		`%"`+filename+`"%`, `%"`+filename2+`"%`, `%"`+filename3+`"%`, `%"`+filename4+`"%`, `%"`+filename5+`"%`,
	).Find(&scenes).Error
	if err != nil {
		tlog.Errorf("Could not match %s by filename: %s", unescapedFilename, err)
	}

	if len(scenes) == 0 && config.Config.Advanced.UseAltSrcInFileMatching {
		// A scene from an alternate source may record the filename even when
		// the main scene does not.
		var extrefs []models.ExternalReference
		db.Preload("XbvrLinks").Where(
			"external_source like 'alternate scene %' and external_data LIKE ? OR external_data LIKE ? OR external_data LIKE ? OR external_data LIKE ? OR external_data LIKE ?",
			`%"`+filename+`%`, `%"`+filename2+`%`, `%"`+filename3+`%`, `%"`+filename4+`%`, `%"`+filename5+`%`,
		).Find(&extrefs)
		if len(extrefs) == 1 && len(extrefs[0].XbvrLinks) == 1 {
			var scene models.Scene
			if err := db.First(&scene, extrefs[0].XbvrLinks[0].InternalDbId).Error; err != nil {
				return false
			}
			var names []string
			if err := json.Unmarshal([]byte(scene.FilenamesArr), &names); err != nil {
				return false
			}
			names = append(names, file.Filename)
			if encoded, err := json.Marshal(names); err == nil {
				scene.FilenamesArr = string(encoded)
			}
			if err := models.SaveWithRetry(db, &scene); err != nil {
				tlog.Errorf("Could not save scene %s: %s", scene.SceneID, err)
			}
			scenes = append(scenes, scene)
		}
	}

	if len(scenes) == 1 {
		file.SceneID = scenes[0].ID
		if err := models.SaveWithRetry(db, file); err != nil {
			tlog.Errorf("Could not attach %s to scene %s: %s", unescapedFilename, scenes[0].SceneID, err)
			return false
		}
		refreshSceneStatus(&scenes[0])
		return true
	}

	if config.Config.Storage.MatchOhash && config.Config.Advanced.StashApiKey != "" {
		hash := file.OsHash
		if len(hash) < 16 {
			// The hash in xbvr is sometimes shorter than 16; pad with zeros.
			hash = strings.Repeat("0", 16-len(hash)) + hash
		}
		queryVariable := `
				{"input":{
					"fingerprints": {					
						"value": "` + hash + `",
						"modifier": "INCLUDES"
					},				
					"page": 1
				}
				}`
		stashMatches := scrape.GetScenePage(queryVariable)
		for _, match := range stashMatches.Data.QueryScenes.Scenes {
			if match.ID == "" {
				continue
			}
			var externalRefLink models.ExternalReferenceLink
			db.Where(&models.ExternalReferenceLink{ExternalSource: "stashdb scene", ExternalId: match.ID}).First(&externalRefLink)
			if externalRefLink.ID == 0 {
				continue
			}

			file.SceneID = externalRefLink.InternalDbId
			if err := models.SaveWithRetry(db, file); err != nil {
				tlog.Errorf("Could not attach %s to scene %d: %s", unescapedFilename, externalRefLink.InternalDbId, err)
				return false
			}

			var scene models.Scene
			db.First(&scene, externalRefLink.InternalDbId)

			var names []string
			json.Unmarshal([]byte(scene.FilenamesArr), &names)
			names = append(names, file.Filename)
			if encoded, err := json.Marshal(names); err == nil {
				scene.FilenamesArr = string(encoded)
			}
			models.SaveWithRetry(db, &scene)
			models.AddAction(scene.SceneID, "match", "filenames_arr", scene.FilenamesArr)
			refreshSceneStatus(&scene)
			tlog.Infof("File %s matched to Scene %s using stashdb hash %s", unescapedFilename, scene.SceneID, hash)
			return true
		}
	}

	return false
}

// escapeForJSONMatch makes a filename safe for the LIKE query against the
// JSON-encoded filenames_arr column.
func escapeForJSONMatch(s string) string {
	var buffer bytes.Buffer
	json.HTMLEscape(&buffer, []byte(s))
	return buffer.String()
}
