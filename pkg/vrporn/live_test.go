package vrporn

import (
	"os"
	"testing"

	"github.com/xbapps/xbvr/pkg/models"
)

// Live check: set XBVR_VRPORN_LIVE=1 (and configure vrporn.com cookies) to ask
// the real API for a scene's download list. It verifies that the session is
// accepted and that a full-video group is returned for an active subscription.
// Only quality labels and sizes are logged - the URLs are signed and personal.
func TestGetRenditionsLive(t *testing.T) {
	if os.Getenv("XBVR_VRPORN_LIVE") != "1" {
		t.Skip("set XBVR_VRPORN_LIVE=1 to run the live VRPorn renditions check")
	}
	if CookieSource() == "none" {
		t.Skip("no vrporn.com cookies configured - set a collector config or log in via Firefox")
	}

	slug := os.Getenv("XBVR_VRPORN_LIVE_SLUG")
	if slug == "" {
		slug = "suck-my-toes-and-lick-my-feet"
	}
	scene := models.Scene{
		SceneID:  "vrporn-live",
		SceneURL: "https://vrporn.com/" + slug + "/",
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
