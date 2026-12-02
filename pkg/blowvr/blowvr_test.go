package blowvr

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xbapps/xbvr/pkg/models"
)

func withBlowVRTestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	origAPI, origSite, origJar, origScript := apiBase, siteBase, jarFn, scriptBase
	apiBase = srv.URL
	siteBase = srv.URL
	scriptBase = srv.URL
	jarFn = func() (map[string]string, error) {
		return map[string]string{"session": "abc", "XSRF-TOKEN": "token%3D1"}, nil
	}
	t.Cleanup(func() {
		srv.Close()
		apiBase, siteBase, jarFn, scriptBase = origAPI, origSite, origJar, origScript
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

func TestQualityFromURL(t *testing.T) {
	cases := map[string]string{
		"https://cdn.example/BLOWVR_some_scene_8K_180x180_3dh.mp4":        "8K",
		"https://cdn.example/BLOWVR_some_scene_4K_180x180_sbs.mp4?sig=8k": "4K",
		"https://cdn.example/videos/HD_180x180_3dh/file":                  "HD",
		"https://cdn.example/scene.mp4":                                   "",
	}
	for in, want := range cases {
		if got := QualityFromURL(in); got != want {
			t.Errorf("QualityFromURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDownloadFileDirectSkipsAuthorisation(t *testing.T) {
	var accountCalls int
	var gotCookie string
	srv := withBlowVRTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/account/download" {
			accountCalls++
			w.WriteHeader(http.StatusForbidden)
			return
		}
		gotCookie = r.Header.Get("Cookie")
		_, _ = w.Write([]byte("video-bytes"))
	})

	dest := filepath.Join(t.TempDir(), "out.mp4")
	done, err := DownloadFileDirect(context.Background(), srv.URL+"/8K_180x180_3dh.mp4", dest, func(int64, int64) {})
	if err != nil {
		t.Fatalf("DownloadFileDirect: %v", err)
	}
	if done != int64(len("video-bytes")) {
		t.Errorf("wrote %d bytes, want %d", done, len("video-bytes"))
	}
	if accountCalls != 0 {
		t.Errorf("account endpoint was called %d times, want 0", accountCalls)
	}
	if !strings.Contains(gotCookie, "session=abc") {
		t.Errorf("file request did not carry the session cookie: %q", gotCookie)
	}
	raw, err := os.ReadFile(dest)
	if err != nil || string(raw) != "video-bytes" {
		t.Fatalf("file contents = %q, %v", raw, err)
	}
}

func TestDownloadFileAuthorisesFirst(t *testing.T) {
	var accountCalls int
	srv := withBlowVRTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/account/download" {
			accountCalls++
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write([]byte("video-bytes"))
	})

	dest := filepath.Join(t.TempDir(), "out.mp4")
	if _, err := DownloadFile(context.Background(), srv.URL+"/8K_180x180_3dh.mp4", dest, func(int64, int64) {}); err != nil {
		t.Fatalf("DownloadFile: %v", err)
	}
	if accountCalls != 1 {
		t.Errorf("account endpoint was called %d times, want 1", accountCalls)
	}
}

func TestDownloadFileFallsBackWhenAuthorisationRefused(t *testing.T) {
	var accountCalls int
	srv := withBlowVRTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/account/download" {
			accountCalls++
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"msg":"You have reached your daily download limit!"}`))
			return
		}
		_, _ = w.Write([]byte("video-bytes"))
	})

	dest := filepath.Join(t.TempDir(), "out.mp4")
	if _, err := DownloadFile(context.Background(), srv.URL+"/8K_180x180_3dh.mp4", dest, func(int64, int64) {}); err != nil {
		t.Fatalf("DownloadFile: %v", err)
	}
	if accountCalls != 1 {
		t.Errorf("account endpoint was called %d times, want 1", accountCalls)
	}
	if raw, err := os.ReadFile(dest); err != nil || string(raw) != "video-bytes" {
		t.Fatalf("file contents = %q, %v", raw, err)
	}
}

func TestDownloadFileReportsSiteReasonWhenTransferFails(t *testing.T) {
	srv := withBlowVRTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/account/download" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"msg":"trial accounts cannot download"}`))
			return
		}
		w.WriteHeader(http.StatusForbidden)
	})

	dest := filepath.Join(t.TempDir(), "out.mp4")
	_, err := DownloadFile(context.Background(), srv.URL+"/8K_180x180_3dh.mp4", dest, func(int64, int64) {})
	if err == nil || !strings.Contains(err.Error(), "trial accounts cannot download") {
		t.Fatalf("err = %v, want the site's reason in the message", err)
	}
}

func TestRenditionsFromPage(t *testing.T) {
	page := []byte(`<script>{"downLoadVideoListForFront":[` +
		`{"url":"https:\\u002F\\u002Fmov.blowvr.com\\u002Fblowvr_some-scene\\u002FBLOWVR_some-scene_8K_180x180_3dh.mp4?secure=a==,1","quality":"8K"},` +
		`{"url":"https:\\u002F\\u002Fmov.blowvr.com\\u002Fblowvr_some-scene\\u002FBLOWVR_some-scene_4K_180x180_3dh.mp4?secure=b==,1"}]}</script>` +
		`<video src="https:\\u002F\\u002Ftrailers.blowvr.com\\u002Fblowvr_some-scene\\u002FBLOWVR_some-scene_trailer_8K_180x180_3dh.mp4?secure=c"></video>`)
	sizes := map[string]int64{"8K_180x180_3dh": 123}

	out := renditionsFromPage(page, "some-scene", sizes)
	if len(out) != 2 {
		t.Fatalf("got %d renditions, want 2 (trailer must be skipped): %+v", len(out), out)
	}
	if out[0].Quality != "8K" || !strings.Contains(out[0].URL, "/BLOWVR_some-scene_8K_180x180_3dh.mp4?") {
		t.Errorf("first rendition = %+v, want the decoded 8K URL", out[0])
	}
	if out[0].Size != 123 {
		t.Errorf("size = %d, want the API's videoFiles size", out[0].Size)
	}
	if out[1].Quality != "4K" {
		t.Errorf("second rendition = %+v, want 4K", out[1])
	}
}

func TestGetRenditionsFallsBackToScenePage(t *testing.T) {
	var pageCookie string
	withBlowVRTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/videos/some-scene":
			_, _ = w.Write([]byte(`{"status":{"code":1,"message":"Ok"},"data":{"item":{"slug":"some-scene",` +
				`"videoFiles":[{"qualityKey":"8K_180x180_3dh","fileSize":99}],"downLoadVideoListForFront":[]}}}`))
		case "/video/some-scene/":
			pageCookie = r.Header.Get("Cookie")
			_, _ = w.Write([]byte(`<script>{"downLoadVideoListForFront":[{"url":"https:\\u002F\\u002Fmov.blowvr.com\\u002Fblowvr_some-scene\\u002FBLOWVR_some-scene_8K_180x180_3dh.mp4?secure=a==,1"}]}</script>`))
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
	})

	rs, err := GetRenditions(models.Scene{SceneURL: "https://blowvr.com/video/some-scene/"})
	if err != nil {
		t.Fatalf("GetRenditions: %v", err)
	}
	if len(rs) != 1 || rs[0].Quality != "8K" || rs[0].Size != 99 {
		t.Fatalf("renditions = %+v, want the page fallback with the API size", rs)
	}
	if !strings.Contains(pageCookie, "session=abc") {
		t.Errorf("page request did not carry the session cookie: %q", pageCookie)
	}
}

func TestToyScriptLocation(t *testing.T) {
	srv := withBlowVRTestServer(t, func(w http.ResponseWriter, r *http.Request) {})
	scene := models.Scene{SceneURL: "https://blowvr.com/video/some-scene/"}

	got, err := ToyScriptURL(scene)
	if err != nil {
		t.Fatalf("ToyScriptURL: %v", err)
	}
	want := srv.URL + "/blowvr_some_scene/MISC/BLOWVR_some_scene_toy.funscript"
	if got != want {
		t.Errorf("ToyScriptURL = %q, want %q", got, want)
	}
	if name := ExpectedScriptFilename(scene); name != "BLOWVR_some_scene_toy.funscript" {
		t.Errorf("ExpectedScriptFilename = %q", name)
	}
	names := ScriptFilenames("some-scene")
	if len(names) != 2 || names[0] != "BLOWVR_some_scene_toy.funscript" {
		t.Errorf("ScriptFilenames = %#v", names)
	}
}

func TestDownloadScript(t *testing.T) {
	withBlowVRTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing.funscript" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write([]byte(`{"actions":[]}`))
	})

	dest := filepath.Join(t.TempDir(), "out.funscript")
	done, err := DownloadScript(context.Background(), siteBase+"/toy.funscript", dest, func(int64, int64) {})
	if err != nil {
		t.Fatalf("DownloadScript: %v", err)
	}
	if done != int64(len(`{"actions":[]}`)) {
		t.Errorf("wrote %d bytes", done)
	}
	if raw, err := os.ReadFile(dest); err != nil || string(raw) != `{"actions":[]}` {
		t.Fatalf("file contents = %q, %v", raw, err)
	}

	if _, err := DownloadScript(context.Background(), siteBase+"/missing.funscript", filepath.Join(t.TempDir(), "x.funscript"), func(int64, int64) {}); !errors.Is(err, ErrNoScript) {
		t.Errorf("missing script err = %v, want ErrNoScript", err)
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
