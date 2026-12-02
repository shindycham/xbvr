package blowvr

import (
	"os"
	"strings"
	"testing"

	"github.com/xbapps/xbvr/pkg/models"
)

// Live check: set XBVR_BLOWVR_LIVE=1 (and configure blowvr.com cookies) to ask
// the real API for a scene's download list. Instead of the collector config or
// Firefox profile, a Cookie header can be supplied in XBVR_BLOWVR_COOKIE, which
// makes the check usable without writing anything to the database:
//
//	XBVR_BLOWVR_LIVE=1 XBVR_BLOWVR_COOKIE='session=...' go test ./pkg/blowvr -run TestGetRenditionsLive -v
//
// It verifies that the session is accepted and what the payload carries. Only
// quality labels, sizes and URL hosts are logged - the URLs are signed and
// personal.
func TestGetRenditionsLive(t *testing.T) {
	if os.Getenv("XBVR_BLOWVR_LIVE") != "1" {
		t.Skip("set XBVR_BLOWVR_LIVE=1 to run the live BlowVR renditions check")
	}
	if raw := os.Getenv("XBVR_BLOWVR_COOKIE"); raw != "" {
		origJar := jarFn
		jarFn = func() (map[string]string, error) { return parseCookieHeader(raw), nil }
		t.Cleanup(func() { jarFn = origJar })
	} else if CookieSource() == "none" {
		t.Skip("no blowvr.com cookies configured - set XBVR_BLOWVR_COOKIE, a collector config, or log in via Firefox")
	}
	if jar, err := jarFn(); err == nil {
		t.Logf("cookie count: %d", len(jar))
	}

	scene := models.Scene{
		SceneID:  "blowvr-live",
		SceneURL: "https://blowvr.com/video/clinical-blowjob-with-shawty-temptation/",
	}
	rs, err := GetRenditions(scene)
	if err != nil {
		if raw, perr := fetchScenePage("clinical-blowjob-with-shawty-temptation"); perr == nil {
			parsed := renditionsFromPage(raw, "clinical-blowjob-with-shawty-temptation", nil)
			t.Logf("page len=%d mov=%d list=%d parsed=%d", len(raw), strings.Count(string(raw), "mov.blowvr.com"), strings.Count(string(raw), "downLoadVideoListForFront"), len(parsed))
		} else {
			t.Logf("page fetch failed: %v", perr)
		}
		t.Fatalf("GetRenditions: %v", err)
	}
	if len(rs) == 0 {
		t.Fatal("no renditions returned")
	}
	for _, r := range rs {
		t.Logf("quality=%s height=%d size=%d url=%t host=%s", r.Quality, r.Height, r.Size, r.URL != "", urlHost(r.URL))
	}
}

func parseCookieHeader(raw string) map[string]string {
	jar := map[string]string{}
	for _, part := range strings.Split(raw, ";") {
		name, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || strings.TrimSpace(name) == "" {
			continue
		}
		jar[strings.TrimSpace(name)] = strings.TrimSpace(value)
	}
	return jar
}

func urlHost(raw string) string {
	if i := strings.Index(raw, "//"); i >= 0 {
		rest := raw[i+2:]
		if j := strings.IndexAny(rest, "/?#"); j >= 0 {
			rest = rest[:j]
		}
		return rest
	}
	return ""
}
