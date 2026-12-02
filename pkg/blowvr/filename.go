package blowvr

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/xbapps/xbvr/pkg/models"
)

// legacyQualities are the quality keys the previous HTML scraper recorded. They
// stay in the filename list so files downloaded before the current 2K-8K
// line-up still match a scene on rescan.
var legacyQualities = []string{
	"8K_180x180_3dh", "6K_180x180_3dh", "5K_180x180_3dh", "4K_180x180_3dh",
	"HD_180x180_3dh", "HQ_180x180_3dh", "PSVRHQ_180x180_3dh", "UHD_180x180_3dh",
	"PSVRHQ_180_sbs", "PSVR_mono", "HQ_mono360", "HD_mono360", "PSVRHQ_ou",
	"UHD_3dv", "HD_3dv", "HQ_3dv",
}

var filenameReplacements = map[string]string{
	":": ";",
	"/": "⁄",
	"|": "¦",
	"*": "#",
	"?": "¿",
}

func sanitizeName(s string) string {
	for old, replacement := range filenameReplacements {
		s = strings.ReplaceAll(s, old, replacement)
	}
	return strings.TrimSpace(s)
}

// qualityKey expands a display label ("8K") to the API's quality key
// ("8K_180x180_3dh"). A key that is already complete is returned unchanged.
func qualityKey(quality string) string {
	q := strings.TrimSpace(quality)
	if strings.Contains(q, "_") {
		return q
	}
	if q == "" {
		return ""
	}
	return strings.ToUpper(q) + "_180x180_3dh"
}

// Filenames lists every name a scene's file may have on disk: the uppercase
// BLOWVR_... name the site's downloads use, the BlowVR_... spelling the old
// scraper recorded, and the legacy qualities.
func Filenames(shortName string, qualities []string) []string {
	short := strings.TrimSpace(shortName)
	if short == "" {
		return nil
	}
	short = sanitizeName(strings.ReplaceAll(short, " ", "_"))

	all := make([]string, 0, len(qualities)+len(legacyQualities))
	all = append(all, qualities...)
	all = append(all, legacyQualities...)

	var names []string
	seen := map[string]bool{}
	for _, q := range all {
		q = strings.TrimSpace(q)
		if q == "" {
			continue
		}
		for _, prefix := range []string{"BLOWVR_", "BlowVR_"} {
			name := prefix + short + "_" + q + ".mp4"
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	return names
}

// knownFilename returns the recorded filename that belongs to a quality.
func knownFilename(scene models.Scene, quality string) string {
	if strings.TrimSpace(scene.FilenamesArr) == "" {
		return ""
	}
	var names []string
	if err := json.Unmarshal([]byte(scene.FilenamesArr), &names); err != nil {
		return ""
	}
	token := "_" + QualityLabel(quality) + "_"

	var canonical, legacy, anyMP4 string
	for _, name := range names {
		if !strings.Contains(strings.ToUpper(name), strings.ToUpper(token)) {
			continue
		}
		switch {
		case strings.HasPrefix(name, "BLOWVR_") && canonical == "":
			canonical = name
		case strings.HasPrefix(name, "BlowVR_") && legacy == "":
			legacy = name
		case strings.HasSuffix(strings.ToLower(name), ".mp4") && anyMP4 == "":
			anyMP4 = name
		}
	}
	if canonical != "" {
		return canonical
	}
	if legacy != "" {
		return legacy
	}
	return anyMP4
}

// ExpectedFilename returns the name xbvr should save this scene under. The
// scraper records the same names, so a finished download links to its scene on
// the rescan without relying on the release-name matcher.
func ExpectedFilename(scene models.Scene, quality string) string {
	if name := knownFilename(scene, quality); name != "" {
		return name
	}
	slug, err := SceneSlug(scene)
	if err != nil || slug == "" {
		slug = scene.SceneID
	}
	short := sanitizeName(strings.ReplaceAll(slug, "-", "_"))
	return fmt.Sprintf("BLOWVR_%s_%s.mp4", short, qualityKey(quality))
}
