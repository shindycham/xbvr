package blowvr

import (
	"os"
	"testing"

	"github.com/xbapps/xbvr/pkg/models"
)

// Live check: set XBVR_BLOWVR_LIVE=1 (and configure blowvr.com cookies) to ask
// the real API for a scene's download list. It verifies that the session is
// accepted and that the payload still carries downLoadVideoListForFront.
// Only quality labels and sizes are logged - the URLs are signed and personal.
func TestGetRenditionsLive(t *testing.T) {
	if os.Getenv("XBVR_BLOWVR_LIVE") != "1" {
		t.Skip("set XBVR_BLOWVR_LIVE=1 to run the live BlowVR renditions check")
	}
	if CookieSource() == "none" {
		t.Skip("no blowvr.com cookies configured - set a collector config or log in via Firefox")
	}

	scene := models.Scene{
		SceneID:  "blowvr-live",
		SceneURL: "https://blowvr.com/video/clinical-blowjob-with-shawty-temptation/",
	}
	rs, err := GetRenditions(scene)
	if err != nil {
		t.Fatalf("GetRenditions: %v", err)
	}
	if len(rs) == 0 {
		t.Fatal("no renditions returned")
	}
	for _, r := range rs {
		t.Logf("quality=%s height=%d size=%d", r.Quality, r.Height, r.Size)
	}
}
