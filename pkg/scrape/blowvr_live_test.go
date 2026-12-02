package scrape

import (
	"os"
	"testing"
	"time"

	"github.com/xbapps/xbvr/pkg/models"
)

// Live checks: set XBVR_BLOWVR_LIVE=1 to scrape blowvr.com through its content
// API. They are excluded from normal `go test` runs, like the other live tests.
func blowvrLive(t *testing.T) {
	t.Helper()
	if os.Getenv("XBVR_BLOWVR_LIVE") != "1" {
		t.Skip("set XBVR_BLOWVR_LIVE=1 to run the live BlowVR scrape")
	}
}

func TestBlowVRScrapeSingleLive(t *testing.T) {
	blowvrLive(t)

	wg := &models.ScrapeWG{}
	wg.Add(1)
	out := make(chan models.ScrapedScene, 4)

	go func() {
		_ = BlowVR(wg, false, nil, out, "https://blowvr.com/video/clinical-blowjob-with-shawty-temptation/", "", true)
	}()

	select {
	case sc := <-out:
		t.Logf("scene id=%s title=%q tags=%d cast=%d covers=%d gallery=%d filenames=%d trailer=%s",
			sc.SceneID, sc.Title, len(sc.Tags), len(sc.Cast), len(sc.Covers), len(sc.Gallery), len(sc.Filenames), sc.TrailerType)
		if sc.SceneID == "" || sc.Title == "" || sc.SiteID == "" {
			t.Fatalf("incomplete scraped scene: %+v", sc)
		}
		if len(sc.Filenames) == 0 {
			t.Error("expected generated filenames")
		}
		if len(sc.Cast) == 0 {
			t.Error("expected cast")
		}
	case <-time.After(90 * time.Second):
		t.Fatal("timed out waiting for a scraped scene")
	}
}

func TestBlowVRScrapeListLive(t *testing.T) {
	blowvrLive(t)

	wg := &models.ScrapeWG{}
	wg.Add(1)
	out := make(chan models.ScrapedScene, 128)

	go func() {
		_ = BlowVR(wg, false, nil, out, "", "", true)
		close(out)
	}()

	count := 0
	seen := map[string]bool{}
	for sc := range out {
		count++
		if sc.SceneID == "" || sc.Title == "" || sc.HomepageURL == "" {
			t.Errorf("incomplete scene: %+v", sc)
		}
		if seen[sc.SceneID] {
			t.Errorf("scene %s was emitted twice", sc.SceneID)
		}
		seen[sc.SceneID] = true
		if len(sc.Filenames) == 0 {
			t.Errorf("scene %s has no filenames", sc.SceneID)
		}
	}
	if count == 0 {
		t.Fatal("page 1 produced no scenes")
	}
	t.Logf("scraped %d scenes from page 1", count)
}
