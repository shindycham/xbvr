package vrporn

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/xbapps/xbvr/pkg/models"
)

var filenameReplacements = map[string]string{
	":":  ";",
	"/":  "⁄",
	"|":  "¦",
	"*":  "#",
	"?":  "¿",
	"\"": "'",
	"\\": "⁄",
	"<":  "‹",
	">":  "›",
}

func sanitizeName(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	for old, replacement := range filenameReplacements {
		s = strings.ReplaceAll(s, old, replacement)
	}
	return strings.Join(strings.Fields(s), " ")
}

func sanitizeToken(s string) string {
	s = sanitizeName(s)
	s = strings.ReplaceAll(s, " ", "")
	if s == "" {
		return "video"
	}
	return s
}

func siteLabel(site string) string {
	site = strings.TrimSpace(site)
	site = strings.TrimSuffix(site, " (Custom VRPorn)")
	site = strings.TrimSuffix(site, " (VRPorn)")
	if site == "" {
		return "VRPorn"
	}
	return site
}

// FilenameQualities lists the quality tokens xbvr generates filenames for. The
// scraper records the same names so a finished download links to its scene on
// the next rescan.
func FilenameQualities() []string {
	return []string{"2K", "3K", "4K", "5K", "6K", "8K", "HD", "SD"}
}

// BuildFilenameFrom constructs the canonical VRPorn filename from primitives,
// so the scraper and the downloader produce identical names.
func BuildFilenameFrom(site, title, slug, quality string) string {
	title = sanitizeName(title)
	if title == "" {
		title = slug
	}
	return fmt.Sprintf("VRPorn_%s_%s_%s_%s.mp4",
		sanitizeName(siteLabel(site)), title, sanitizeToken(quality), slug)
}

// BuildFilename constructs the canonical filename for a scene.
func BuildFilename(scene models.Scene, quality string) string {
	slug, err := SceneSlug(scene)
	if err != nil {
		slug = scene.SceneID
	}
	return BuildFilenameFrom(scene.Site, scene.Title, slug, quality)
}

// ExpectedFilename returns the name xbvr should save this scene under at the
// given quality. A filename the scraper already recorded is preferred, so the
// download lands exactly where a rescan expects it.
func ExpectedFilename(scene models.Scene, quality string) string {
	if name := knownFilename(scene, quality); name != "" {
		return name
	}
	return BuildFilename(scene, quality)
}

func knownFilename(scene models.Scene, quality string) string {
	if strings.TrimSpace(scene.FilenamesArr) == "" {
		return ""
	}
	var names []string
	if err := json.Unmarshal([]byte(scene.FilenamesArr), &names); err != nil {
		return ""
	}
	token := "_" + sanitizeToken(quality) + "_"
	var canonical, anyMP4 string
	for _, name := range names {
		if !strings.Contains(strings.ToUpper(name), strings.ToUpper(token)) {
			continue
		}
		switch {
		case strings.HasPrefix(name, "VRPorn_") && strings.HasSuffix(strings.ToLower(name), ".mp4"):
			if canonical == "" {
				canonical = name
			}
		case strings.HasSuffix(strings.ToLower(name), ".mp4") && anyMP4 == "":
			anyMP4 = name
		}
	}
	if canonical != "" {
		return canonical
	}
	return anyMP4
}
