package vrporn

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xbapps/xbvr/pkg/config"
	"github.com/xbapps/xbvr/pkg/models"
)

// withTestServer points the provider at a local server and a fixed cookie jar,
// so the full request/parse path can be tested without a live session.
func withTestServer(t *testing.T, handler http.HandlerFunc, cookies map[string]string) {
	t.Helper()

	srv := httptest.NewServer(handler)
	origAPI, origUser, origSite, origJar, origSave := apiBase, userAPIBase, siteBase, jarFn, saveConfig
	origCfg := config.Config

	// Start every test from a clean downloader configuration; a previous test
	// may have enabled automatic refresh or stored a rotated token.
	config.Config.VRPornDownloader.AutoRefreshToken = false
	config.Config.VRPornDownloader.RefreshToken = ""
	config.Config.VRPornDownloader.UseFirefoxCookies = true

	apiBase = srv.URL
	userAPIBase = srv.URL
	siteBase = srv.URL
	jarFn = func() (map[string]string, error) { return cookies, nil }
	saveConfig = func() {}
	clearCachedToken()

	t.Cleanup(func() {
		srv.Close()
		apiBase, userAPIBase, siteBase = origAPI, origUser, origSite
		jarFn, saveConfig, config.Config = origJar, origSave, origCfg
		clearCachedToken()
	})
}

func makeToken(expiry time.Time, usc int) string {
	payload, _ := json.Marshal(map[string]interface{}{"exp": expiry.Unix(), "usc": usc, "ue": "user@example.com"})
	return "header." + base64.RawURLEncoding.EncodeToString(payload) + ".signature"
}

func testScene(slug string) models.Scene {
	return models.Scene{SceneID: "vrporn-test", SceneURL: "https://vrporn.com/" + slug + "/"}
}

func writeJSON(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(body))
}

func TestSceneSlug(t *testing.T) {
	cases := map[string]string{
		"https://vrporn.com/some-scene/":              "some-scene",
		"https://vrporn.com/some-scene":               "some-scene",
		"https://vrporn.com/some-scene/?utm_source=x": "some-scene",
		"https://www.vrporn.com/some-scene/":          "some-scene",
		"https://vrporn.com/studio/eroticsinners/":    "",
		"https://vrporn.com/":                         "",
	}
	for in, want := range cases {
		scene := models.Scene{SceneURL: in}
		got, err := SceneSlug(scene)
		if want == "" {
			if err == nil {
				t.Errorf("SceneSlug(%q) = %q, want an error", in, got)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("SceneSlug(%q) = %q, %v", in, got, err)
		}
	}
}

func TestIsScene(t *testing.T) {
	if !IsScene(models.Scene{SceneURL: "https://vrporn.com/some-scene/"}) {
		t.Error("expected URL match")
	}
	if !IsScene(models.Scene{SceneID: "vrporn-abc"}) {
		t.Error("expected SceneID match")
	}
	if IsScene(models.Scene{SceneURL: "https://www.vrsmash.com/video/x/", SceneID: "vrsmash-1"}) {
		t.Error("expected a non-VRPorn scene to be rejected")
	}
}

func TestQualityAndHeight(t *testing.T) {
	labels := map[string]string{
		"8k": "8K", "6K": "6K", "4k": "4K", "hq": "2K", "sd": "SD", "uhd": "4K", "weird": "WEIRD",
	}
	for in, want := range labels {
		if got := QualityLabel(in); got != want {
			t.Errorf("QualityLabel(%q) = %q, want %q", in, got, want)
		}
	}
	heights := map[string]int{"2K": 1440, "4K": 2160, "5K": 2700, "6K": 3240, "8K": 4320, "SD": 1080, "bogus": 0}
	for in, want := range heights {
		if got := HeightFromQuality(in); got != want {
			t.Errorf("HeightFromQuality(%q) = %d, want %d", in, got, want)
		}
	}
}

const paidBody = `{"status":{"code":1,"message":"Ok"},"data":{"item":{` +
	`"id":"abc","slug":"some-scene","name":"Some Scene","time":600,"paidTime":600,` +
	`"isFreeVideo":false,"isHideDownload":false,` +
	`"sourcesDownload":{"paid":{` +
	`"8k":{"name":"8k","path":"https://cdn/8k.mp4","size":8000},` +
	`"4k":{"name":"4k","path":"https://cdn/4k.mp4","size":4000}}}}}}`

func TestGetRenditionsPaid(t *testing.T) {
	token := makeToken(time.Now().Add(time.Hour), 100)
	withTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+token {
			t.Errorf("Authorization = %q, want the session token", got)
		}
		if !strings.Contains(r.Header.Get("Cookie"), "atoken="+token) {
			t.Errorf("expected the cookie jar to be sent, got %q", r.Header.Get("Cookie"))
		}
		writeJSON(w, paidBody)
	}, map[string]string{"atoken": token})

	rs, err := GetRenditions(testScene("some-scene"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rs) != 2 {
		t.Fatalf("expected 2 renditions, got %d: %+v", len(rs), rs)
	}
	if rs[0].Quality != "4K" || rs[0].Height != 2160 || rs[0].Size != 4000 {
		t.Errorf("unexpected first rendition: %+v", rs[0])
	}
	if rs[1].Quality != "8K" || rs[1].Height != 4320 {
		t.Errorf("expected ascending 4K/8K, got %+v", rs)
	}
}

func TestGetRenditionsFreeTrailerIsError(t *testing.T) {
	body := `{"status":{"code":1},"data":{"item":{` +
		`"time":600,"paidTime":600,"isFreeVideo":false,` +
		`"sourcesDownload":{"free":{"4k":{"name":"4k","path":"https://cdn/trailer.mp4","size":10,"length":180}}}}}}`

	withTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("did not expect an Authorization header without a token, got %q", got)
		}
		writeJSON(w, body)
	}, nil)

	_, err := GetRenditions(testScene("some-scene"))
	if err == nil || !strings.Contains(err.Error(), "free trailer") {
		t.Fatalf("expected a trailer/subscription error, got %v", err)
	}
}

func TestGetRenditionsFreeFullVideo(t *testing.T) {
	body := `{"status":{"code":1},"data":{"item":{` +
		`"time":600,"paidTime":600,"isFreeVideo":true,` +
		`"sourcesDownload":{"free":{"8k":{"name":"8k","path":"https://cdn/full.mp4","size":10,"length":600}}}}}}`

	withTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, body)
	}, nil)

	rs, err := GetRenditions(testScene("some-scene"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rs) != 1 || rs[0].Quality != "8K" {
		t.Fatalf("expected the free full video, got %+v", rs)
	}
}

func TestGetRenditionsExpiredSubscription(t *testing.T) {
	token := makeToken(time.Now().Add(time.Hour), 300)
	withTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, paidBody)
	}, map[string]string{"atoken": token})

	_, err := GetRenditions(testScene("some-scene"))
	if err == nil || !strings.Contains(err.Error(), "subscription is not active") {
		t.Fatalf("expected an expired subscription error, got %v", err)
	}
}

func TestGetRenditionsHideDownload(t *testing.T) {
	body := `{"status":{"code":1},"data":{"item":{"isHideDownload":true,"sourcesDownload":{}}}}`
	withTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, body)
	}, nil)

	_, err := GetRenditions(testScene("some-scene"))
	if err == nil || !strings.Contains(err.Error(), "does not offer downloads") {
		t.Fatalf("expected a hide-download error, got %v", err)
	}
}

func TestSubscriptionStatus(t *testing.T) {
	exp := time.Now().Add(time.Hour)
	cases := map[int]bool{
		0:   false, // no claim: leave it to the API
		100: false, // active
		200: false, // canceled but inside the billing period
		1:   true,  // inactive
		300: true,  // expired
		999: true,  // unknown is not treated as premium
	}
	for usc, want := range cases {
		if got := subscriptionExpired(makeToken(exp, usc)); got != want {
			t.Errorf("subscriptionExpired(usc=%d) = %v, want %v", usc, got, want)
		}
	}
	if subscriptionExpired("opaque-token") {
		t.Error("an opaque token must not be judged locally")
	}
}

func TestGetRenditionsRefreshOnUnauthorized(t *testing.T) {
	oldToken := makeToken(time.Now().Add(time.Hour), 100)
	newToken := makeToken(time.Now().Add(2*time.Hour), 100)

	var refreshCalls int
	withTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/auth/refresh-token":
			refreshCalls++
			if got := r.URL.Query().Get("refresh_token"); got != "refresh-1" {
				t.Errorf("refresh_token = %q, want refresh-1", got)
			}
			writeJSON(w, `{"data":{"token":{"atoken":"`+newToken+`","rtoken":"refresh-2"}}}`)
		case "/post/some-scene":
			if r.Header.Get("Authorization") == "Bearer "+oldToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.Header.Get("Authorization") != "Bearer "+newToken {
				t.Errorf("unexpected Authorization %q after refresh", r.Header.Get("Authorization"))
			}
			writeJSON(w, paidBody)
		}
	}, map[string]string{"atoken": oldToken})

	config.Config.VRPornDownloader.AutoRefreshToken = true
	config.Config.VRPornDownloader.RefreshToken = "refresh-1"

	rs, err := GetRenditions(testScene("some-scene"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rs) == 0 || refreshCalls != 1 {
		t.Fatalf("expected one refresh and renditions, got %d refresh calls and %+v", refreshCalls, rs)
	}
	if config.Config.VRPornDownloader.RefreshToken != "refresh-2" {
		t.Errorf("rotated refresh token was not persisted: %q", config.Config.VRPornDownloader.RefreshToken)
	}
}

func TestGetRenditionsReportsRefreshFailure(t *testing.T) {
	body := `{"status":{"code":1},"data":{"item":{` +
		`"time":600,"paidTime":600,"isFreeVideo":false,` +
		`"sourcesDownload":{"free":{"4k":{"name":"4k","path":"https://cdn/trailer.mp4","size":10,"length":180}}}}}}`

	withTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/refresh-token" {
			w.WriteHeader(465)
			return
		}
		writeJSON(w, body)
	}, nil)
	config.Config.VRPornDownloader.AutoRefreshToken = true
	config.Config.VRPornDownloader.RefreshToken = "revoked"

	_, err := GetRenditions(testScene("some-scene"))
	if err == nil || !strings.Contains(err.Error(), "session refresh failed") {
		t.Fatalf("expected the refresh failure to explain the trailer-only answer, got %v", err)
	}
}

func TestRefreshRejected(t *testing.T) {
	withTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(465)
		_, _ = w.Write([]byte(`{"status":{"code":401,"message":"revoked"}}`))
	}, nil)

	_, _, err := refreshAccessToken("bad")
	if err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("expected a rejected refresh token error, got %v", err)
	}
}

func TestExpectedFilename(t *testing.T) {
	scene := models.Scene{
		SceneID:  "vrporn-abc",
		SceneURL: "https://vrporn.com/some-scene/",
		Site:     "Erotic Sinners (VRPorn)",
		Title:    "Some Scene: Part 1",
	}
	want := "VRPorn_Erotic Sinners_Some Scene; Part 1_4K_some-scene.mp4"
	if got := BuildFilename(scene, "4K"); got != want {
		t.Errorf("BuildFilename = %q, want %q", got, want)
	}

	// A recorded filename wins, so a rescrape does not move the target.
	scene.FilenamesArr = `["VRPorn_Erotic Sinners_Some Scene; Part 1_4K_some-scene.mp4"]`
	if got := ExpectedFilename(scene, "4K"); got != want {
		t.Errorf("ExpectedFilename = %q, want the recorded %q", got, want)
	}
}

func TestBuildFilenameFallbacks(t *testing.T) {
	scene := models.Scene{SceneID: "vrporn-abc", Title: ""}
	want := "VRPorn_VRPorn_vrporn-abc_8K_vrporn-abc.mp4"
	if got := BuildFilename(scene, "8K"); got != want {
		t.Errorf("BuildFilename = %q, want %q", got, want)
	}
}

func TestDownloadFile(t *testing.T) {
	token := makeToken(time.Now().Add(time.Hour), 100)
	payload := []byte("fake video bytes")

	var gotAuth, gotCookie string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotCookie = r.Header.Get("Cookie")
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	origJar, origCfg := jarFn, config.Config
	jarFn = func() (map[string]string, error) {
		return map[string]string{"atoken": token}, nil
	}
	config.Config.VRPornDownloader.AutoRefreshToken = false
	clearCachedToken()
	defer func() {
		jarFn, config.Config = origJar, origCfg
		clearCachedToken()
	}()

	dest := filepath.Join(t.TempDir(), "video.mp4")
	done, err := DownloadFile(t.Context(), srv.URL+"/file.mp4", dest, nil)
	if err != nil {
		t.Fatalf("DownloadFile: %v", err)
	}
	if done != int64(len(payload)) {
		t.Errorf("downloaded %d bytes, want %d", done, len(payload))
	}
	if gotAuth != "Bearer "+token {
		t.Errorf("Authorization = %q, want the bearer token", gotAuth)
	}
	if !strings.Contains(gotCookie, "atoken="+token) {
		t.Errorf("Cookie = %q, want the session cookie", gotCookie)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Errorf("destination file missing: %v", err)
	}
}

func TestDownloadGroupPrefersPaid(t *testing.T) {
	groups := map[string]map[string]apiSource{
		"free": {"4k": {Path: "https://cdn/trailer.mp4"}},
		"paid": {"8k": {Path: "https://cdn/full.mp4"}},
	}
	name, _ := downloadGroup(groups)
	if name != "paid" {
		t.Errorf("downloadGroup = %q, want paid", name)
	}

	groups = map[string]map[string]apiSource{
		"free":    {"4k": {Path: "https://cdn/trailer.mp4"}},
		"premium": {"6k": {Path: "https://cdn/full.mp4"}},
	}
	if name, _ := downloadGroup(groups); name != "premium" {
		t.Errorf("downloadGroup = %q, want premium", name)
	}
}

func ExampleQualityLabel() {
	fmt.Println(QualityLabel("8K_180x180_3dh"))
	// Output: 8K
}
