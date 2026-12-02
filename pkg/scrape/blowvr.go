package scrape

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/thoas/go-funk"
	"github.com/tidwall/gjson"

	"github.com/xbapps/xbvr/pkg/blowvr"
	"github.com/xbapps/xbvr/pkg/models"
)

// BlowVR is scraped through the JSON content API that the site itself uses.
// The old VRBangers HTML scraper stopped finding the catalogue after the site
// moved to Nuxt: the listing page renders only the first dozen scenes and no
// pagination link, so most of the library was never seen. The API exposes the
// same metadata the page renders, paged, and does not change when the layout
// does.
const (
	blowvrSiteBase    = "https://blowvr.com"
	blowvrContentHost = "https://content.blowvr.com"
	blowvrAPIBase     = blowvrContentHost + "/api/content/v1/videos"
	blowvrPageSize    = 36
)

type blowvrImage struct {
	Permalink string `json:"permalink"`
	Previews  []struct {
		Permalink string `json:"permalink"`
		SizeAlias string `json:"sizeAlias"`
	} `json:"previews"`
}

type blowvrModel struct {
	ID    string `json:"id"`
	Slug  string `json:"slug"`
	Title string `json:"title"`
}

type blowvrCategory struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

type blowvrSource struct {
	URL     string `json:"url"`
	Src     string `json:"src"`
	Quality string `json:"quality"`
}

type blowvrItem struct {
	ID                 string           `json:"id"`
	Slug               string           `json:"slug"`
	Title              string           `json:"title"`
	Description        string           `json:"description"`
	PublishedAt        int64            `json:"publishedAt"`
	Poster             blowvrImage      `json:"poster"`
	HeroImg            blowvrImage      `json:"heroImg"`
	SliderImage        blowvrImage      `json:"sliderImage"`
	VideoPreviewPoster string           `json:"videoPreviewPoster"`
	GalleryImages      []blowvrImage    `json:"galleryImages"`
	Categories         []blowvrCategory `json:"categories"`
	Models             []blowvrModel    `json:"models"`
	VideoFiles         []struct {
		QualityKey string `json:"qualityKey"`
		FileSize   int64  `json:"fileSize"`
	} `json:"videoFiles"`
	VideoSettings struct {
		Duration         int      `json:"duration"`
		VideoShortName   string   `json:"videoShortName"`
		DownloadsQuality []string `json:"downloadsQuality"`
	} `json:"videoSettings"`
	HasToyScript       bool `json:"hasToyScript"`
	VideoPlayerSources struct {
		Full    []blowvrSource `json:"full"`
		Trailer []blowvrSource `json:"trailer"`
	} `json:"videoPlayerSources"`
}

type blowvrListResponse struct {
	Status struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"status"`
	Data struct {
		Items []blowvrItem `json:"items"`
		Pages int          `json:"pages"`
	} `json:"data"`
}

type blowvrDetailResponse struct {
	Status struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"status"`
	Data struct {
		Item blowvrItem `json:"item"`
	} `json:"data"`
}

// blowvrSceneSlug extracts the slug from a public scene URL. Both the regular
// page (/video/<slug>/) and the embed form (/embed/<slug>/) are accepted.
func blowvrSceneSlug(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "video" || parts[i] == "embed" {
			return parts[i+1]
		}
	}
	return ""
}

func blowvrFeedURL(page int) string {
	return blowvrAPIBase + "?page=" + strconv.Itoa(page) + "&limit=" + strconv.Itoa(blowvrPageSize) + "&sort=latest"
}

func blowvrDetailURL(slug string) string {
	return blowvrAPIBase + "/" + url.PathEscape(slug)
}

// blowvrAssetURL turns the API's site-relative upload paths into absolute URLs.
func blowvrAssetURL(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if strings.HasPrefix(p, "http://") || strings.HasPrefix(p, "https://") {
		return p
	}
	return blowvrContentHost + "/" + strings.TrimPrefix(p, "/")
}

// blowvrPlainText strips the rich-text markup the API returns in descriptions.
func blowvrPlainText(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(s))
	if err != nil {
		return s
	}
	return strings.Join(strings.Fields(doc.Text()), " ")
}

func blowvrSiteID(item blowvrItem) string {
	// The previous scraper used the tail of the Mongo object id, and existing
	// scene_ids are keyed on it; keep that so a rescan updates rather than
	// duplicates the scene.
	if len(item.ID) > 15 {
		return item.ID[15:]
	}
	return item.ID
}

// buildBlowVRScene maps one API item to a scraped scene.
func buildBlowVRScene(slug string, item blowvrItem) (models.ScrapedScene, bool) {
	if item.Slug == "" {
		item.Slug = slug
	}
	if item.Title == "" || item.Slug == "" {
		return models.ScrapedScene{}, false
	}

	sc := models.ScrapedScene{}
	sc.ScraperID = "blowvr"
	sc.SceneType = "VR"
	sc.Studio = "VRBangers"
	sc.Site = "BlowVR"
	sc.SiteID = blowvrSiteID(item)
	sc.SceneID = "blowvr-" + sc.SiteID
	sc.HomepageURL = blowvrSiteBase + "/video/" + item.Slug + "/"
	sc.Title = strings.TrimSpace(item.Title)
	sc.Synopsis = blowvrPlainText(item.Description)

	if item.PublishedAt > 0 {
		sc.Released = time.Unix(item.PublishedAt, 0).UTC().Format("2006-01-02")
	}
	if item.VideoSettings.Duration > 0 {
		sc.Duration = item.VideoSettings.Duration / 60
	}

	for _, p := range []string{item.Poster.Permalink, item.HeroImg.Permalink, item.SliderImage.Permalink} {
		if u := blowvrAssetURL(p); u != "" && !funk.ContainsString(sc.Covers, u) {
			sc.Covers = append(sc.Covers, u)
		}
	}

	for _, g := range item.GalleryImages {
		path := g.Permalink
		for _, preview := range g.Previews {
			if strings.EqualFold(preview.SizeAlias, "XL") && preview.Permalink != "" {
				path = preview.Permalink
				break
			}
		}
		if u := blowvrAssetURL(path); u != "" && !funk.ContainsString(sc.Gallery, u) {
			sc.Gallery = append(sc.Gallery, u)
		}
		if len(sc.Covers) == 0 && len(sc.Gallery) > 0 {
			sc.Covers = append(sc.Covers, sc.Gallery[0])
		}
	}

	for _, c := range item.Categories {
		tag := strings.ToLower(strings.TrimSpace(c.Name))
		if tag != "" && !funk.ContainsString(sc.Tags, tag) {
			sc.Tags = append(sc.Tags, tag)
		}
	}

	sc.ActorDetails = make(map[string]models.ActorDetails)
	for _, m := range item.Models {
		name := strings.TrimSpace(m.Title)
		if name == "" {
			continue
		}
		if !funk.ContainsString(sc.Cast, name) {
			sc.Cast = append(sc.Cast, name)
		}
		details := models.ActorDetails{Source: "blowvr scrape"}
		if m.Slug != "" {
			details.ProfileUrl = blowvrSiteBase + "/model/" + m.Slug + "/"
		}
		sc.ActorDetails[name] = details
	}

	short := item.VideoSettings.VideoShortName
	if short == "" {
		short = item.Slug
	}
	qualities := make([]string, 0, len(item.VideoSettings.DownloadsQuality)+len(item.VideoFiles))
	qualities = append(qualities, item.VideoSettings.DownloadsQuality...)
	for _, f := range item.VideoFiles {
		qualities = append(qualities, f.QualityKey)
	}
	sc.Filenames = blowvr.Filenames(short, qualities)
	if item.HasToyScript {
		sc.Filenames = append(sc.Filenames, blowvr.ScriptFilenames(short)...)
	}

	if len(item.VideoPlayerSources.Trailer) > 0 {
		var trailer models.VideoSourceResponse
		for _, s := range item.VideoPlayerSources.Trailer {
			u := s.Src
			if u == "" {
				u = s.URL
			}
			if u != "" {
				trailer.VideoSources = append(trailer.VideoSources, models.VideoSource{URL: u, Quality: s.Quality})
			}
		}
		if len(trailer.VideoSources) > 0 {
			sc.TrailerType = "urls"
			if b, err := json.Marshal(trailer); err == nil {
				sc.TrailerSrc = string(b)
			}
		}
	} else if item.VideoPreviewPoster != "" {
		// The API only returns its own trailer sources to members; guests get
		// the short preview clip, which is what the public page plays too.
		sc.TrailerType = "url"
		sc.TrailerSrc = item.VideoPreviewPoster
	}

	return sc, true
}

// BlowVR scrapes blowvr.com through its content API.
func BlowVR(wg *models.ScrapeWG, updateSite bool, knownScenes []string, out chan<- models.ScrapedScene, singleSceneURL string, singeScrapeAdditionalInfo string, limitScraping bool) error {
	defer wg.Done()
	logScrapeStart("blowvr", "BlowVR")

	client := NewRestyClient()
	client.SetTimeout(60 * time.Second)
	sem := make(chan struct{}, 6)
	apiWG := sync.WaitGroup{}

	fetchJSON := func(u string) gjson.Result {
		req := client.R().
			SetHeader("User-Agent", UserAgent).
			SetHeader("Accept", "application/json")
		// A blowvr-scraper collector config can add headers or member cookies,
		// which the API uses to expose additional metadata.
		SetupRestyRequest(GetCoreDomain("blowvr.com")+"-scraper", req)

		resp, err := req.Get(u)
		if err != nil {
			log.Errorf("blowvr: request failed for %s: %v", u, err)
			return gjson.Result{}
		}
		if resp.StatusCode() != 200 {
			log.Errorf("blowvr: HTTP %d for %s", resp.StatusCode(), u)
			return gjson.Result{}
		}
		return gjson.Parse(resp.String())
	}

	processScene := func(slug string, listItem gjson.Result) {
		defer apiWG.Done()

		detail := fetchJSON(blowvrDetailURL(slug))
		item := gjson.Get(detail.Raw, "data.item")
		if !item.Exists() {
			// A detail failure must not drop a scene that the listing already
			// described; fall back to the list item.
			item = listItem
		}
		if !item.Exists() {
			log.Errorf("blowvr: no metadata returned for %s", slug)
			return
		}

		var parsed blowvrItem
		if err := json.Unmarshal([]byte(item.Raw), &parsed); err != nil {
			log.Errorf("blowvr: could not parse metadata for %s: %v", slug, err)
			return
		}

		sc, ok := buildBlowVRScene(slug, parsed)
		if !ok {
			log.Errorf("blowvr: scene %s has no title", slug)
			return
		}

		log.Infof("Scraping [%s] %s", sc.SceneID, sc.Title)
		out <- sc
	}

	if singleSceneURL != "" {
		slug := blowvrSceneSlug(singleSceneURL)
		if slug == "" {
			log.Errorf("blowvr: could not parse scene slug from %s", singleSceneURL)
		} else {
			apiWG.Add(1)
			processScene(slug, gjson.Result{})
		}
	} else {
		page := 1
		for {
			list := fetchJSON(blowvrFeedURL(page))
			items := gjson.Get(list.Raw, "data.items")
			if !items.IsArray() || len(items.Array()) == 0 {
				break
			}

			items.ForEach(func(_, it gjson.Result) bool {
				slug := it.Get("slug").String()
				if slug == "" {
					return true
				}
				homepage := blowvrSiteBase + "/video/" + slug + "/"
				if funk.ContainsString(knownScenes, homepage) {
					return true
				}
				sem <- struct{}{}
				apiWG.Add(1)
				go func(s string, listItem gjson.Result) {
					defer func() { <-sem }()
					processScene(s, listItem)
				}(slug, it)
				return true
			})

			totalPages := int(gjson.Get(list.Raw, "data.pages").Int())
			if limitScraping || totalPages == 0 || page >= totalPages {
				break
			}
			page++
			time.Sleep(250 * time.Millisecond)
		}
	}

	apiWG.Wait()

	if updateSite {
		updateSiteLastUpdate("blowvr")
	}
	logScrapeFinished("blowvr", "BlowVR")
	return nil
}

func init() {
	registerScraper("blowvr", "BlowVR", "https://blowvr.com/favicon/apple-touch-icon-180x180.png", "blowvr.com", BlowVR)
}
