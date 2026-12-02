package blowvr

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xbapps/xbvr/pkg/models"
)

func withBlowVRTestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	origAPI, origSite, origJar := apiBase, siteBase, jarFn
	apiBase = srv.URL
	siteBase = srv.URL
	jarFn = func() (map[string]string, error) {
		return map[string]string{"session": "abc", "XSRF-TOKEN": "token%3D1"}, nil
	}
	t.Cleanup(func() {
		srv.Close()
		apiBase, siteBase, jarFn = origAPI, origSite, origJar
	})
	return srv
}

func TestSceneSlug(t *testing.T) {
	cases := map[string]string{
		"https://blowvr.com/video/some-scene/": "some-scene",
		"https://blowvr.com/embed/some-scene/": "some-scene",
		"https://blowvr.com/category/x/":       "",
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
	if !IsScene(models.Scene{SceneURL: "https://blowvr.com/video/x/"}) {
		t.Error("expected URL match")
	}
	if !IsScene(models.Scene{SceneID: "blowvr-abc"}) {
		t.Error("expected SceneID match")
	}
	if IsScene(models.Scene{SceneURL: "https://www.vrsmash.com/video/x/", SceneID: "vrsmash-1"}) {
		t.Error("expected a non-BlowVR scene to be rejected")
	}
}

func TestQualityLabel(t *testing.T) {
	cases := map[string]string{
		"8K_180x180_3dh": "8K",
		"8k":             "8K",
		"  4K 180":       "4K",
		"":               "",
	}
	for in, want := range cases {
		if got := QualityLabel(in); got != want {
			t.Errorf("QualityLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHeightFromQuality(t *testing.T) {
	cases := map[string]int{"2K": 1440, "3K": 1620, "4K": 2160, "5K": 2700, "6K": 3240, "8K": 4320, "bogus": 0}
	for in, want := range cases {
		if got := HeightFromQuality(in); got != want {
			t.Errorf("HeightFromQuality(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestParseSize(t *testing.T) {
	if got := parseSize("1 GB"); got != 1<<30 {
		t.Errorf("parseSize(1 GB) = %d", got)
	}
	if got := parseSize("3,5 MB"); got != int64(3.5*(1<<20)) {
		t.Errorf("parseSize(3,5 MB) = %d", got)
	}
	if got := parseSize("unknown"); got != 0 {
		t.Errorf("parseSize(unknown) = %d, want 0", got)
	}
}

func TestRenditionsFromDownloadList(t *testing.T) {
	sizes := map[string]int64{"8K_180x180_3dh": 3761996014}
	sources := []apiSource{
		{URL: "https://cdn/4k.mp4", Quality: "4K_180x180_3dh", Label: "4K"},
		{URL: "https://cdn/8k.mp4", Quality: "8K_180x180_3dh", Label: "8K", Size: "3.76 GB"},
		{URL: "https://cdn/8k-dup.mp4", Quality: "8K_180x180_3dh", Label: "8K"},
		{URL: "", Quality: "6K_180x180_3dh"},
	}
	out := renditionsFrom(sources, sizes)
	if len(out) != 2 {
		t.Fatalf("got %d renditions, want 2: %+v", len(out), out)
	}
	if out[0].Quality != "8K" || out[0].URL != "https://cdn/8k.mp4" {
		t.Errorf("first rendition = %+v, want the 8K entry", out[0])
	}
	if out[0].Size != 3761996014 {
		t.Errorf("size = %d, want the videoFiles size", out[0].Size)
	}
	if out[0].Height != 4320 || out[0].Provider != "blowvr" || out[0].Codec != "h264" {
		t.Errorf("unexpected rendition metadata: %+v", out[0])
	}
}

func TestGetRenditions(t *testing.T) {
	var gotCookie, gotCSRF string
	withBlowVRTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/videos/some-scene" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		gotCookie = r.Header.Get("Cookie")
		gotCSRF = r.Header.Get("X-XSRF-TOKEN")
		body := map[string]interface{}{
			"status": map[string]interface{}{"code": 1, "message": "Ok"},
			"data": map[string]interface{}{
				"item": map[string]interface{}{
					"slug":       "some-scene",
					"videoFiles": []map[string]interface{}{{"qualityKey": "6K_180x180_3dh", "fileSize": 2853776618}},
					"downLoadVideoListForFront": []map[string]interface{}{
						{"url": "https://cdn/6k.mp4", "quality": "6K_180x180_3dh", "label": "6K", "size": "2.66 GB"},
					},
				},
			},
		}
		_ = json.NewEncoder(w).Encode(body)
	})

	rs, err := GetRenditions(models.Scene{SceneURL: "https://blowvr.com/video/some-scene/"})
	if err != nil {
		t.Fatalf("GetRenditions: %v", err)
	}
	if len(rs) != 1 || rs[0].Quality != "6K" || rs[0].URL != "https://cdn/6k.mp4" {
		t.Fatalf("renditions = %+v", rs)
	}
	if rs[0].Size != 2853776618 {
		t.Errorf("size = %d, want the numeric videoFiles size", rs[0].Size)
	}
	if !strings.Contains(gotCookie, "session=abc") {
		t.Errorf("request did not carry the session cookie: %q", gotCookie)
	}
	if gotCSRF != "token=1" {
		t.Errorf("XSRF header = %q, want the decoded cookie value", gotCSRF)
	}
}

func TestGetRenditionsFindsRenamedDownloadList(t *testing.T) {
	withBlowVRTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":{"code":1},"data":{"item":{"downloadVideoListForFront":[{"url":"https://cdn/4k.mp4","quality":"4K_180x180_3dh","label":"4K"}]}}}`))
	})
	rs, err := GetRenditions(models.Scene{SceneURL: "https://blowvr.com/video/some-scene/"})
	if err != nil {
		t.Fatalf("GetRenditions: %v", err)
	}
	if len(rs) != 1 || rs[0].Quality != "4K" {
		t.Fatalf("renditions = %+v", rs)
	}
}

func TestGetRenditionsReportsMissingAuthorisation(t *testing.T) {
	withBlowVRTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":{"code":1,"message":"Ok"},"data":{"item":{"slug":"some-scene","downLoadVideoListForFront":[]}}}`))
	})
	_, err := GetRenditions(models.Scene{SceneURL: "https://blowvr.com/video/some-scene/"})
	if err == nil || !strings.Contains(err.Error(), "no download links") {
		t.Fatalf("err = %v, want a clear authorisation message", err)
	}
}

func TestAuthorizeDownload(t *testing.T) {
	var gotQuery string
	withBlowVRTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/account/download" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		gotQuery = r.URL.Query().Get("url")
		w.WriteHeader(http.StatusOK)
	})
	fileURL := "https://cdn/8k.mp4?sig=1&exp=2"
	if err := authorizeDownload(fileURL); err != nil {
		t.Fatalf("authorizeDownload: %v", err)
	}
	if gotQuery != fileURL {
		t.Errorf("url query = %q, want %q", gotQuery, fileURL)
	}
}

func TestAuthorizeDownloadSurfacesLimit(t *testing.T) {
	withBlowVRTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"msg":"You have reached your daily download limit!"}`))
	})
	err := authorizeDownload("https://cdn/8k.mp4")
	if err == nil || !strings.Contains(err.Error(), "daily download limit") {
		t.Fatalf("err = %v, want the site's limit message", err)
	}
}

func TestAuthorizeDownloadRejectsStaleSession(t *testing.T) {
	withBlowVRTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(419)
	})
	err := authorizeDownload("https://cdn/8k.mp4")
	if err == nil || !strings.Contains(err.Error(), "session token") {
		t.Fatalf("err = %v, want a session-token hint", err)
	}
}

func TestAuthorizeDownloadRejectsRedirectedSession(t *testing.T) {
	withBlowVRTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/404", http.StatusFound)
	})
	err := authorizeDownload("https://cdn/8k.mp4")
	if err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("err = %v, want a not-logged-in hint", err)
	}
}

func TestAccountMessageFallsBackToBody(t *testing.T) {
	if got := accountMessage(strings.NewReader("plain reason")); got != "plain reason" {
		t.Errorf("accountMessage = %q", got)
	}
	if got := accountMessage(strings.NewReader("")); got == "" {
		t.Error("expected a placeholder message for an empty body")
	}
}

func TestFilenames(t *testing.T) {
	names := Filenames("some_scene", []string{"8K_180x180_3dh"})
	for _, want := range []string{
		"BLOWVR_some_scene_8K_180x180_3dh.mp4",
		"BlowVR_some_scene_8K_180x180_3dh.mp4",
		"BlowVR_some_scene_UHD_3dv.mp4",
	} {
		found := false
		for _, n := range names {
			if n == want {
				found = true
			}
		}
		if !found {
			t.Errorf("Filenames missing %q", want)
		}
	}
}

func TestExpectedFilenamePrefersRecordedName(t *testing.T) {
	scene := models.Scene{
		SceneURL:     "https://blowvr.com/video/some-scene/",
		FilenamesArr: `["BlowVR_some_scene_8K_180x180_3dh.mp4","BLOWVR_some_scene_8K_180x180_3dh.mp4"]`,
	}
	got := ExpectedFilename(scene, "8K")
	if got != "BLOWVR_some_scene_8K_180x180_3dh.mp4" {
		t.Errorf("ExpectedFilename = %q, want the canonical BLOWVR_ name", got)
	}
}

func TestExpectedFilenameFallback(t *testing.T) {
	scene := models.Scene{SceneURL: "https://blowvr.com/video/some-scene/", SceneID: "blowvr-1"}
	got := ExpectedFilename(scene, "4K")
	if got != "BLOWVR_some_scene_4K_180x180_3dh.mp4" {
		t.Errorf("ExpectedFilename = %q", got)
	}
}
