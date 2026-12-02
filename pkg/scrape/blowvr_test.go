package scrape

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/xbapps/xbvr/pkg/blowvr"
)

func TestBlowVRSceneSlug(t *testing.T) {
	cases := map[string]string{
		"https://blowvr.com/video/fiery-blowjob-with-elsa-jean/": "fiery-blowjob-with-elsa-jean",
		"https://blowvr.com/embed/fiery-blowjob-with-elsa-jean/": "fiery-blowjob-with-elsa-jean",
		"https://blowvr.com/video/x?utm=1":                       "x",
		"https://blowvr.com/category/babe/":                      "",
	}
	for in, want := range cases {
		if got := blowvrSceneSlug(in); got != want {
			t.Errorf("blowvrSceneSlug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBlowVRFeedURL(t *testing.T) {
	got := blowvrFeedURL(3)
	for _, want := range []string{"page=3", "limit=36", "sort=latest", "content.blowvr.com"} {
		if !strings.Contains(got, want) {
			t.Errorf("feed URL %q is missing %q", got, want)
		}
	}
}

const blowvrTestItem = `{
  "id": "6349da36a94295a4490f05c4",
  "slug": "an-example-scene",
  "title": "An Example Scene",
  "description": "<p>Hello <b>world</b> &amp; friends</p>",
  "publishedAt": 1674806460,
  "poster": {"permalink": "/uploads/poster.jpg"},
  "heroImg": {"permalink": "/uploads/hero.jpg"},
  "galleryImages": [
    {"permalink": "/uploads/g1.jpg", "previews": [{"permalink": "/uploads/g1-xl.jpg", "sizeAlias": "XL"}]},
    {"permalink": "/uploads/g2.jpg", "previews": []}
  ],
  "categories": [{"slug": "babe", "name": "Babe"}, {"slug": "8k-vr-blowjob", "name": "8K VR Blowjob"}],
  "models": [{"id": "m1", "slug": "a-performer", "title": "A Performer"}],
  "videoFiles": [{"qualityKey": "8K_180x180_3dh", "fileSize": 3761996014}],
  "videoSettings": {"duration": 752, "videoShortName": "an_example_scene", "downloadsQuality": ["4K_180x180_3dh"]},
  "videoPlayerSources": {"full": [], "trailer": []},
  "hasToyScript": true,
  "videoPreviewPoster": "https://mov.blowvr.com/example/MISC/preview_250p.mp4"
}`

func parseTestItem(t *testing.T, raw string) blowvrItem {
	t.Helper()
	var item blowvrItem
	if err := json.Unmarshal([]byte(raw), &item); err != nil {
		t.Fatalf("unmarshal test item: %v", err)
	}
	return item
}

func TestBuildBlowVRScene(t *testing.T) {
	item := parseTestItem(t, blowvrTestItem)
	sc, ok := buildBlowVRScene("an-example-scene", item)
	if !ok {
		t.Fatal("buildBlowVRScene rejected a complete item")
	}

	if sc.SiteID != "4490f05c4" {
		t.Errorf("SiteID = %q, want the id tail used by the previous scraper", sc.SiteID)
	}
	if sc.SceneID != "blowvr-4490f05c4" {
		t.Errorf("SceneID = %q, existing scenes would be duplicated", sc.SceneID)
	}
	if sc.Site != "BlowVR" || sc.Studio != "VRBangers" {
		t.Errorf("site/studio = %q/%q", sc.Site, sc.Studio)
	}
	if sc.HomepageURL != "https://blowvr.com/video/an-example-scene/" {
		t.Errorf("HomepageURL = %q", sc.HomepageURL)
	}
	if sc.Title != "An Example Scene" {
		t.Errorf("Title = %q", sc.Title)
	}
	if sc.Synopsis != "Hello world & friends" {
		t.Errorf("Synopsis = %q, HTML was not stripped", sc.Synopsis)
	}
	if sc.Released != "2023-01-27" {
		t.Errorf("Released = %q", sc.Released)
	}
	if sc.Duration != 12 {
		t.Errorf("Duration = %d, want 12 minutes", sc.Duration)
	}
	if len(sc.Covers) < 2 || sc.Covers[0] != "https://content.blowvr.com/uploads/poster.jpg" {
		t.Errorf("Covers = %v", sc.Covers)
	}
	if len(sc.Gallery) != 2 || sc.Gallery[0] != "https://content.blowvr.com/uploads/g1-xl.jpg" {
		t.Errorf("Gallery = %v, want the XL preview preferred", sc.Gallery)
	}
	if len(sc.Tags) != 2 || sc.Tags[0] != "babe" || sc.Tags[1] != "8k vr blowjob" {
		t.Errorf("Tags = %v", sc.Tags)
	}
	if len(sc.Cast) != 1 || sc.Cast[0] != "A Performer" {
		t.Errorf("Cast = %v", sc.Cast)
	}
	if details := sc.ActorDetails["A Performer"]; details.ProfileUrl != "https://blowvr.com/model/a-performer/" {
		t.Errorf("ActorDetails = %+v", details)
	}
	if sc.TrailerType != "url" || !strings.HasSuffix(sc.TrailerSrc, "preview_250p.mp4") {
		t.Errorf("TrailerType/TrailerSrc = %q/%q, want the public preview as fallback", sc.TrailerType, sc.TrailerSrc)
	}

	// Both the current download naming and the legacy one must be present so a
	// rescan can match either file.
	wantNames := []string{
		"BLOWVR_an_example_scene_4K_180x180_3dh.mp4",
		"BLOWVR_an_example_scene_8K_180x180_3dh.mp4",
		"BlowVR_an_example_scene_UHD_3dv.mp4",
		"BLOWVR_an_example_scene_toy.funscript",
	}
	for _, want := range wantNames {
		found := false
		for _, name := range sc.Filenames {
			if name == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("Filenames is missing %q", want)
		}
	}
}

func TestBuildBlowVRSceneWithoutToyScript(t *testing.T) {
	raw := strings.Replace(blowvrTestItem, `"hasToyScript": true`, `"hasToyScript": false`, 1)
	item := parseTestItem(t, raw)
	sc, ok := buildBlowVRScene("an-example-scene", item)
	if !ok {
		t.Fatal("buildBlowVRScene rejected the item")
	}
	for _, name := range sc.Filenames {
		if strings.Contains(name, "_toy.funscript") {
			t.Errorf("Filenames has %q for a scene without a toy script", name)
		}
	}
}

func TestBuildBlowVRScenePrefersAPITrailer(t *testing.T) {
	item := parseTestItem(t, `{
	  "id": "6349da36a94295a4490f05c4",
	  "slug": "s", "title": "T",
	  "videoPlayerSources": {"full": [], "trailer": [{"src": "https://cdn/trailer.mp4", "quality": "2K"}]}
	}`)
	sc, ok := buildBlowVRScene("s", item)
	if !ok {
		t.Fatal("scene rejected")
	}
	if sc.TrailerType != "urls" {
		t.Fatalf("TrailerType = %q, want urls", sc.TrailerType)
	}
	var sources struct {
		VideoSources []struct {
			URL     string `json:"url"`
			Quality string `json:"quality"`
		} `json:"video_sources"`
	}
	if err := json.Unmarshal([]byte(sc.TrailerSrc), &sources); err != nil {
		t.Fatalf("TrailerSrc is not JSON: %v", err)
	}
	if len(sources.VideoSources) != 1 || sources.VideoSources[0].URL != "https://cdn/trailer.mp4" {
		t.Errorf("trailer sources = %+v", sources)
	}
}

func TestBuildBlowVRSceneRejectsIncompleteItems(t *testing.T) {
	item := parseTestItem(t, `{"id": "6349da36a94295a4490f05c4", "slug": "s"}`)
	if _, ok := buildBlowVRScene("s", item); ok {
		t.Error("an item without a title must be rejected")
	}
}

// The scraper and the downloader must agree on filenames, otherwise a finished
// download only links through the release matcher.
func TestBlowVRFilenamesComeFromSharedBuilder(t *testing.T) {
	item := parseTestItem(t, blowvrTestItem)
	sc, _ := buildBlowVRScene("an-example-scene", item)
	shared := blowvr.Filenames("an_example_scene", []string{"8K_180x180_3dh"})
	for _, want := range shared {
		found := false
		for _, got := range sc.Filenames {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("scraper filenames are missing %q", want)
		}
	}
}
