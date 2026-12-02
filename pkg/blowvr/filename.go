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

// shortName returns the underscore spelling of the scene slug used in the
// site's filenames, falling back to the scene ID.
func shortName(scene models.Scene) string {
	slug, err := SceneSlug(scene)
	if err != nil || slug == "" {
		slug = scene.SceneID
	}
	return sanitizeName(strings.ReplaceAll(slug, "-", "_"))
}

// ExpectedFilename returns the name xbvr should save this scene under. The
// scraper records the same names, so a finished download links to its scene on
// the rescan without relying on the release-name matcher.
func ExpectedFilename(scene models.Scene, quality string) string {
	if name := knownFilename(scene, quality); name != "" {
		return name
	}
	return fmt.Sprintf("BLOWVR_%s_%s.mp4", shortName(scene), qualityKey(quality))
}

// ToyScriptURL is the site's fixed location for the scene's toy script. The
// file is public; scenes without toy support answer with 404.
func ToyScriptURL(scene models.Scene) (string, error) {
	slug, err := SceneSlug(scene)
	if err != nil {
		return "", err
	}
	short := sanitizeName(strings.ReplaceAll(slug, "-", "_"))
	return fmt.Sprintf("%s/%s/MISC/BLOWVR_%s_toy.funscript", scriptBase, "blowvr_"+short, short), nil
}

// ExpectedScriptFilename is the name xbvr saves the toy script under. It is
// recorded by the scraper, so a rescan links it to the scene by filename.
func ExpectedScriptFilename(scene models.Scene) string {
	return fmt.Sprintf("BLOWVR_%s_toy.funscript", shortName(scene))
}

// ScriptFilenames lists the names a scene's toy script may have on disk.
func ScriptFilenames(short string) []string {
	short = sanitizeName(strings.ReplaceAll(short, "-", "_"))
	if short == "" {
		return nil
	}
	return []string{
		"BLOWVR_" + short + "_toy.funscript",
		"BlowVR_" + short + "_toy.funscript",
	}
}
