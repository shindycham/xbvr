package tasks

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jinzhu/gorm"

	"github.com/xbapps/xbvr/pkg/config"
	"github.com/xbapps/xbvr/pkg/models"
)

// File mapping status
// -------------------
//
// "completed" on the Downloads page only means that the transfer and, for a
// grab, the import into the library folder finished. A separate step attaches
// the resulting file to a scene: by recorded filename, by alternate source, by
// StashDB hash, or by parsing the release name. That step can fail - a release
// name the matcher does not understand, a studio that has not been scraped yet,
// or a setting the user has not corrected - and the scene then stays
// unavailable even though the download is "completed".
//
// MappingInfo is persisted with the download and grab snapshots so the UI can
// say whether the file made it into the library, and offer a re-check after the
// user changes the matching settings.

const (
	// MappingStatusPending means the file was just imported and the mapping
	// result is not known yet.
	MappingStatusPending = "pending"
	// MappingStatusChecking is set while a re-check is running.
	MappingStatusChecking = "checking"
	// MappingStatusMapped means the file belongs to a scene.
	MappingStatusMapped = "mapped"
	// MappingStatusUnmapped means the file exists but no scene was attached.
	MappingStatusUnmapped = "unmapped"
)

// MappingInfo is the mapping result for one downloaded or imported file.
type MappingInfo struct {
	Status     string `json:"status"`
	SceneDBID  uint   `json:"scene_db_id,omitempty"`
	SceneID    string `json:"scene_id,omitempty"`
	SceneTitle string `json:"scene_title,omitempty"`
	// SceneAvailable reports whether the mapped scene is actually usable (its
	// file exists on a mounted volume). A file can be mapped and still not show
	// up in the library when the volume is not mounted.
	SceneAvailable bool `json:"scene_available"`
	// FilePath is the indexed path that was used for the match. It can differ
	// from the recorded destination after the user moved the file; the history
	// entry is updated to it so the next check finds the file directly.
	FilePath  string    `json:"file_path,omitempty"`
	CheckedAt time.Time `json:"checked_at,omitempty"`
	Error     string    `json:"error,omitempty"`
}

// lookupFileMapping reads the current mapping without changing anything. It is
// a seam so tests can check the history logic without a library database.
var lookupFileMapping = checkFileMapping

// remapDestination retries the matching for one file. It is a seam for tests.
var remapDestination = remapFile

// checkFileMapping returns the mapping status of an already indexed file.
func checkFileMapping(destination string) MappingInfo {
	info := MappingInfo{Status: MappingStatusUnmapped, CheckedAt: time.Now()}
	if strings.TrimSpace(destination) == "" {
		info.Error = "no destination file was recorded"
		return info
	}

	db, err := models.GetDB()
	if err != nil {
		info.Error = err.Error()
		return info
	}
	defer db.Close()

	file, ok := resolveFileRow(db, destination)
	if !ok {
		info.Error = "the file is not indexed in the library yet"
		return info
	}
	info.FilePath = file.GetPath()
	return mappingForFile(db, file, info.CheckedAt)
}

// remapFile retries the matching for a file after the user changed a mapping
// setting. It resolves the current library row first, so a file that was moved
// into the library since the download finished is found by its basename, then
// runs the same filename and release-name matching a full rescan uses for that
// one file.
func remapFile(destination string) MappingInfo {
	destination = strings.TrimSpace(destination)
	if destination == "" {
		return MappingInfo{
			Status:    MappingStatusUnmapped,
			CheckedAt: time.Now(),
			Error:     "no destination file was recorded",
		}
	}

	db, err := models.GetDB()
	if err != nil {
		return MappingInfo{
			Status:    MappingStatusUnmapped,
			CheckedAt: time.Now(),
			Error:     err.Error(),
		}
	}
	defer db.Close()

	return remapFileWithDB(db, destination)
}

// remapFileWithDB is remapFile with a caller-supplied database, so the path
// resolution can be tested without the real library.
func remapFileWithDB(db *gorm.DB, destination string) MappingInfo {
	info := MappingInfo{Status: MappingStatusUnmapped, CheckedAt: time.Now()}

	// Resolve before checking the recorded path: after a manual move the old
	// path is gone, but the file is still in the library under a new one.
	file, ok := resolveFileRow(db, destination)
	if !ok {
		// Do not scan a volume here: a check triggered from the Downloads page
		// must stay quick, and a full volume scan can take minutes. The import
		// path already runs a rescan; when that was skipped or the folder is not
		// a configured volume, the user has to fix the volume and rescan.
		if _, err := os.Stat(destination); err != nil {
			info.Error = fmt.Sprintf("the recorded file %q is no longer on disk and was not found in the library", filepath.Base(destination))
		} else if _, inside := volumeContainingPath(db, destination); !inside {
			info.Error = fmt.Sprintf("the recorded file %q is outside the configured storage folders; move it into the library and rescan", filepath.Base(destination))
		} else {
			info.Error = fmt.Sprintf("the recorded file %q is not indexed in the library yet; run a library rescan", filepath.Base(destination))
		}
		return info
	}
	info.FilePath = file.GetPath()
	if file.SceneID != 0 {
		return mappingForFile(db, file, info.CheckedAt)
	}

	tlog := log.WithFields(map[string]interface{}{"task": "mapping", "file": filepath.Base(file.Filename)})
	matched := matchFileByFilename(db, &file, tlog)
	if !matched && config.Config.ReleaseMatching.Enabled {
		studios := loadSceneStudios(db)
		opts := releaseMatchOptions()
		var scrapeSites []string
		matched, scrapeSites = matchFileByReleaseName(db, &file, studios, opts, tlog)
		if !matched && len(scrapeSites) > 0 {
			scheduleAutoScrape(scrapeSites, tlog)
			info.Error = "no scene matched yet; a scrape was started, check again in a moment"
			return info
		}
	}

	info = mappingForFile(db, file, info.CheckedAt)
	if info.Status == MappingStatusUnmapped && info.Error == "" {
		info.Error = "no scene matched this file"
	}
	return info
}

// resolveFileRow finds the library row for a path. When the exact path is
// gone - which is normal after the user moves a finished download into the
// library - a unique file with the same basename is used instead. That lets an
// old history entry heal after a move and rescan.
func resolveFileRow(db *gorm.DB, fullPath string) (models.File, bool) {
	if file, ok := findFileRow(db, fullPath); ok {
		return file, true
	}

	var files []models.File
	if err := db.Where("filename = ? AND type = ?", filepath.Base(fullPath), "video").Limit(2).Find(&files).Error; err != nil {
		return models.File{}, false
	}
	if len(files) == 1 && files[0].VolumeID != 0 {
		return files[0], true
	}
	return models.File{}, false
}

// volumeContainingPath reports whether a path is inside any configured volume.
// It only reads the volume list; it does not scan anything.
func volumeContainingPath(db *gorm.DB, fullPath string) (models.Volume, bool) {
	var volumes []models.Volume
	if err := db.Find(&volumes).Error; err != nil {
		return models.Volume{}, false
	}
	for _, volume := range volumes {
		if pathWithin(volume.Path, fullPath) {
			return volume, true
		}
	}
	return models.Volume{}, false
}

func pathWithin(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// findFileRow looks up the library row for a full path.
func findFileRow(db *gorm.DB, fullPath string) (models.File, bool) {
	var file models.File
	err := db.Where(&models.File{
		Path:     filepath.Dir(fullPath),
		Filename: filepath.Base(fullPath),
		Type:     "video",
	}).First(&file).Error
	if err != nil {
		return models.File{}, false
	}
	return file, true
}

// mappingForFile turns a file row into the status the UI shows.
func mappingForFile(db *gorm.DB, file models.File, checkedAt time.Time) MappingInfo {
	info := MappingInfo{Status: MappingStatusUnmapped, CheckedAt: checkedAt}
	if file.SceneID == 0 {
		return info
	}

	var scene models.Scene
	if err := db.Select("id, scene_id, title, is_available").First(&scene, file.SceneID).Error; err != nil {
		info.Error = "the matched scene no longer exists"
		return info
	}
	info = MappingInfo{
		Status:         MappingStatusMapped,
		SceneDBID:      scene.ID,
		SceneID:        scene.SceneID,
		SceneTitle:     scene.Title,
		SceneAvailable: scene.IsAvailable,
		FilePath:       file.GetPath(),
		CheckedAt:      checkedAt,
	}
	if !scene.IsAvailable {
		info.Error = "the scene is mapped but not available; check that the file exists on a mounted volume"
	}
	return info
}

// updateDownloadMapping refreshes a completed download's mapping status and
// publishes the change. The terminal status makes publishDownload persist it.
func updateDownloadMapping(state *downloadState, destination string) {
	info := lookupFileMapping(destination)

	state.mu.Lock()
	if state.snapshot.Mapping.Status == MappingStatusChecking {
		// A user-triggered re-check is already running and owns the result.
		state.mu.Unlock()
		return
	}
	state.snapshot.Mapping = info
	state.mu.Unlock()
	publishDownload(state)
}

// updateGrabMapping does the same for an imported grab.
func updateGrabMapping(state *grabState, destination string) {
	info := lookupFileMapping(destination)

	state.mu.Lock()
	if state.snapshot.Mapping.Status == MappingStatusChecking {
		state.mu.Unlock()
		return
	}
	state.snapshot.Mapping = info
	state.mu.Unlock()
	publishGrab(state)
}

// mappingCheckTimeout bounds a re-check. A check reads from the database and
// runs the matchers; StashDB and other network lookups already have their own
// timeouts, but this makes sure a future blocking call cannot leave the UI
// stuck on "checking" forever.
const mappingCheckTimeout = 30 * time.Second

// runRemap runs one re-check with a hard deadline.
func runRemap(destination string) MappingInfo {
	result := make(chan MappingInfo, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				result <- MappingInfo{
					Status: MappingStatusUnmapped,
					Error:  fmt.Sprintf("the mapping check failed: %v", r),
				}
			}
		}()
		result <- remapDestination(destination)
	}()

	select {
	case info := <-result:
		return info
	case <-time.After(mappingCheckTimeout):
		return MappingInfo{
			Status: MappingStatusUnmapped,
			Error:  "the mapping check timed out; try again",
		}
	}
}

// RemapDownload starts a fresh mapping attempt for a finished download. The
// work runs in the background: checking one file can scan its volume, and the
// API request must not block on that.
func RemapDownload(id string) (Download, error) {
	downloads.mu.Lock()
	state, ok := downloads.downloads[id]
	downloads.mu.Unlock()
	if !ok {
		return Download{}, fmt.Errorf("download not found")
	}

	snap := state.pub()
	if snap.Status != DownloadStatusCompleted {
		return snap, fmt.Errorf("mapping can only be checked for a completed download")
	}
	if strings.TrimSpace(snap.Destination) == "" {
		return snap, fmt.Errorf("no destination file was recorded for this download")
	}

	state.mu.Lock()
	if state.snapshot.Mapping.Status == MappingStatusChecking {
		snap = state.snapshot
		state.mu.Unlock()
		return snap, nil
	}
	state.snapshot.Mapping = MappingInfo{Status: MappingStatusChecking, CheckedAt: time.Now()}
	snap = state.snapshot
	state.mu.Unlock()
	publishDownload(state)

	go func(destination string, sceneDBID uint) {
		// The history already knows which scene this download was started for.
		// Attach it before the generic matcher runs, so a release name the
		// matcher does not recognise cannot keep a known scene unavailable.
		if sceneDBID != 0 {
			if err := attachFileToScene(destination, sceneDBID); err != nil {
				log.WithFields(map[string]interface{}{
					"task":  "mapping",
					"scene": sceneDBID,
				}).Warnf("Could not attach the file to its known scene: %s", err)
			}
		}
		info := runRemap(destination)
		state.mu.Lock()
		state.snapshot.Mapping = info
		if info.FilePath != "" {
			state.snapshot.Destination = info.FilePath
		}
		state.mu.Unlock()
		publishDownload(state)
	}(snap.Destination, snap.SceneDBID)

	return snap, nil
}

// RemapGrab is the grab counterpart of RemapDownload.
func RemapGrab(id string) (Grab, error) {
	grabStore.mu.Lock()
	state, ok := grabStore.grabs[id]
	grabStore.mu.Unlock()
	if !ok {
		return Grab{}, fmt.Errorf("grab not found")
	}

	snap := state.pub()
	if snap.Status != GrabStatusCompleted {
		return snap, fmt.Errorf("mapping can only be checked for a completed grab")
	}
	if strings.TrimSpace(snap.Destination) == "" {
		return snap, fmt.Errorf("no destination file was recorded for this grab")
	}

	state.mu.Lock()
	if state.snapshot.Mapping.Status == MappingStatusChecking {
		snap = state.snapshot
		state.mu.Unlock()
		return snap, nil
	}
	state.snapshot.Mapping = MappingInfo{Status: MappingStatusChecking, CheckedAt: time.Now()}
	snap = state.snapshot
	state.mu.Unlock()
	publishGrab(state)

	go func(destination string, sceneDBID uint) {
		if sceneDBID != 0 {
			if err := attachFileToScene(destination, sceneDBID); err != nil {
				log.WithFields(map[string]interface{}{
					"task":  "mapping",
					"scene": sceneDBID,
				}).Warnf("Could not attach the file to its known scene: %s", err)
			}
		}
		info := runRemap(destination)
		state.mu.Lock()
		state.snapshot.Mapping = info
		if info.FilePath != "" {
			state.snapshot.Destination = info.FilePath
		}
		state.mu.Unlock()
		publishGrab(state)
	}(snap.Destination, snap.SceneDBID)

	return snap, nil
}

// mappingNeedsRefresh reports whether a persisted mapping status is only a
// placeholder: an old history entry without one, or a check that a restart
// interrupted.
func mappingNeedsRefresh(info MappingInfo) bool {
	switch info.Status {
	case "", MappingStatusPending, MappingStatusChecking:
		return true
	}
	return false
}
