package scrape

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/gocolly/colly/v2"
)

func TestIsNaughtyAmericaChallenge(t *testing.T) {
	challengeHeader := http.Header{}
	challengeHeader.Set("x-amzn-waf-action", "challenge")
	plainHeader := http.Header{}
	plainHeader.Set("content-type", "text/html; charset=utf-8")

	cases := []struct {
		name     string
		response *colly.Response
		want     bool
	}{
		{"nil response", nil, false},
		{"challenge status", &colly.Response{StatusCode: http.StatusAccepted}, true},
		{"challenge page served with 200", &colly.Response{StatusCode: http.StatusOK, Body: []byte(`<script>window.awsWafCookieDomainList = [];</script>`)}, true},
		// The WAF stamps its header onto ordinary 200 responses too, so the
		// header alone must not count as a challenge.
		{"challenge header on an ordinary page", &colly.Response{StatusCode: http.StatusOK, Headers: &challengeHeader, Body: []byte("User-agent: *")}, false},
		{"ordinary page", &colly.Response{StatusCode: http.StatusOK, Headers: &plainHeader}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isNaughtyAmericaChallenge(tc.response); got != tc.want {
				t.Errorf("isNaughtyAmericaChallenge() = %v, want %v", got, tc.want)
			}
		})
	}
}

// The listing and pagination selectors are the part of the scraper that breaks
// silently when the tour is redesigned: they stop matching, nothing is emitted
// and no error is raised. The markup below mirrors the current tour, without
// any real scene data.
func TestNaughtyAmericaSelectors(t *testing.T) {
	const listing = `<!DOCTYPE html>
<html><body>
<div class="site-list" id="sceneContainer">
  <div class="scene-item">
    <a class="contain-img vr-scene-item" href="https://www.naughtyamerica.com/scene/example-scene-111">
      <picture><img class="vr-scene-block" src="//images1.naughtycdn.com/cover.jpg"></picture>
    </a>
    <div class="title-wrapper"><a class="site-title" href="https://www.naughtyamerica.com/site/example">Example Site</a></div>
  </div>
  <div class="scene-item">
    <a class="contain-img" href="https://www.naughtyamerica.com/scene/two-dimensional-scene-222">
      <picture><img src="//images1.naughtycdn.com/cover2.jpg"></picture>
    </a>
  </div>
</div>
<ul class="pagination">
  <li class="disabled"><span><svg class="fa fa-angle-double-left"></svg></span></li>
  <li class="disabled"><span><svg class="fa fa-angle-left"></svg></span></li>
  <li class="active"><span>1</span></li>
  <li class=""><a href="https://www.naughtyamerica.com/vr-porn?page=2#feedTop">2</a></li>
  <li class=""><a href="https://www.naughtyamerica.com/vr-porn?page=3#feedTop">3</a></li>
  <li><a href="https://www.naughtyamerica.com/vr-porn?page=2#feedTop" rel="next"><svg class="fa fa-angle-right"></svg></a></li>
  <li><a href="https://www.naughtyamerica.com/vr-porn?page=29#feedTop" rel="next"><svg class="fa fa-angle-double-right"></svg></a></li>
</ul>
</body></html>`

	doc, err := goquery.NewDocumentFromReader(strings.NewReader(listing))
	if err != nil {
		t.Fatalf("parsing listing markup: %v", err)
	}

	items := doc.Find(naughtyAmericaSceneItemSelector)
	if items.Length() != 1 {
		t.Fatalf("scene item selector matched %d nodes, want 1 (the VR tile only)", items.Length())
	}
	if href, _ := items.Attr("href"); !strings.HasSuffix(href, "-111") {
		t.Errorf("scene item selector matched %q, want the VR scene", href)
	}

	next := doc.Find(naughtyAmericaPaginationSelector)
	if next.Length() != 1 {
		t.Fatalf("pagination selector matched %d nodes, want 1", next.Length())
	}
	if href, _ := next.Attr("href"); !strings.Contains(href, "page=2") {
		t.Errorf("pagination selector matched %q, want the next page", href)
	}
}

// parseNaughtyAmericaScene is the part of the scraper that a redesign breaks
// silently, so it is exercised against markup shaped like the current tour
// page. The values are invented: no real scene or performer data.
func TestParseNaughtyAmericaScene(t *testing.T) {
	const scenePage = `<!DOCTYPE html>
<html><body>
<div class="container scene-page vr-scene">
  <div class="contain-start-card">
    <img class="start-card desktop-only lazyload" width="1279" height="852"
         data-srcset="//images1.naughtycdn.com/cms/nacmscontent/v1/scenes/abcd/scenecode/scene/sfw_horizontal/1279x852c.jpg">
  </div>
  <div class="scene-info" role="region">
    <h1 class="scene-title grey-text">Example Scene Title</h1>
    <h2>
      <span class="scene-title small-text">Featuring:</span>
      <div class="performer-list">
        <span role="listitem"><a class="scene-title grey-text link" href="https://www.naughtyamerica.com/pornstar/example-performer?&amp;custom1=123">Example Performer</a></span>
      </div>
    </h2>
    <h2>
      <span class="scene-title small-text">Site:</span>
      <a class="site-title grey-text link" href="https://www.naughtyamerica.com/site/example-site?&amp;custom1=123">Example Site</a>
    </h2>
    <div class="date-tags">
      <span class="entry-date light-grey-text">Nov 27, 2026</span>
      <div class="duration light-grey-text"><span>|</span> 35 min </div>
    </div>
    <div class="synopsis"><h2>Synopsis:</h2>Example synopsis text.</div>
    <div class="categories">
      <span class="light-grey-text">Categories:</span>
      <a class="cat-tag" href="#" title="Tag One">Tag One</a>,
      <a class="cat-tag" href="#" title="Tag Two">Tag Two</a>
    </div>
  </div>
</div>
</body></html>`

	u, err := url.Parse("https://www.naughtyamerica.com/scene/example-scene-123")
	if err != nil {
		t.Fatalf("parsing scene URL: %v", err)
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(scenePage))
	if err != nil {
		t.Fatalf("parsing scene markup: %v", err)
	}
	resp := &colly.Response{Request: &colly.Request{URL: u}}
	e := colly.NewHTMLElementFromSelectionNode(resp, doc.Selection, doc.Get(0), 0)

	sc, ok := parseNaughtyAmericaScene(e, "naughtyamericavr", "NaughtyAmerica VR")
	if !ok {
		t.Fatal("parseNaughtyAmericaScene() reported the scene page as unparseable")
	}

	if sc.SiteID != "123" {
		t.Errorf("SiteID = %q, want %q", sc.SiteID, "123")
	}
	if sc.SceneID != "naughtyamerica-vr-123" {
		t.Errorf("SceneID = %q, want %q", sc.SceneID, "naughtyamerica-vr-123")
	}
	if want := "Example Site - Example Scene Title"; sc.Title != want {
		t.Errorf("Title = %q, want %q", sc.Title, want)
	}
	if sc.Released != "2026-11-27" {
		t.Errorf("Released = %q, want %q", sc.Released, "2026-11-27")
	}
	if sc.Duration != 35 {
		t.Errorf("Duration = %d, want 35", sc.Duration)
	}
	if sc.Synopsis != "Example synopsis text." {
		t.Errorf("Synopsis = %q, want %q", sc.Synopsis, "Example synopsis text.")
	}
	if len(sc.Tags) != 2 {
		t.Errorf("got %d tags, want 2", len(sc.Tags))
	}
	if len(sc.Cast) != 1 || sc.Cast[0] != "Example Performer" {
		t.Errorf("Cast = %v, want one entry", sc.Cast)
	}
	if got := sc.ActorDetails["Example Performer"].ProfileUrl; got != "https://www.naughtyamerica.com/pornstar/example-performer" {
		t.Errorf("actor profile URL = %q, want the query string stripped", got)
	}

	// The download files are named after the two path segments that follow
	// /scenes/, with the historical "nam" prefix as an alternative.
	if !containsString(sc.Filenames, "abcdscenecode_8kvr265.mp4") {
		t.Errorf("Filenames = %v, want the site+scene base name", sc.Filenames)
	}
	if !containsString(sc.Filenames, "namscenecode_8kvr265.mp4") {
		t.Errorf("Filenames = %v, want the legacy base name", sc.Filenames)
	}

	if len(sc.Covers) != 2 {
		t.Fatalf("got %d covers, want 2", len(sc.Covers))
	}
	if want := "https://images1.naughtycdn.com/cms/nacmscontent/v1/scenes/abcd/scenecode/scene/horizontal/1182x777c.jpg"; sc.Covers[0] != want {
		t.Errorf("cover[0] = %q, want %q", sc.Covers[0], want)
	}
	if want := "https://images1.naughtycdn.com/cms/nacmscontent/v1/scenes/abcd/scenecode/scene/vertical/1182x1788c.jpg"; sc.Covers[1] != want {
		t.Errorf("cover[1] = %q, want %q", sc.Covers[1], want)
	}

	if sc.TrailerType != "heresphere" || !strings.Contains(sc.TrailerSrc, "api.naughtyapi.com/heresphere/123") {
		t.Errorf("trailer = %q / %q, want the heresphere scene API URL", sc.TrailerType, sc.TrailerSrc)
	}
}

func containsString(haystack []string, needle string) bool {
	for _, v := range haystack {
		if v == needle {
			return true
		}
	}
	return false
}
