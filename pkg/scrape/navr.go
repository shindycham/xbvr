package scrape

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gocolly/colly/v2"
	"github.com/mozillazg/go-slugify"
	"github.com/nleeper/goment"
	"github.com/thoas/go-funk"
	"github.com/xbapps/xbvr/pkg/models"
)

const (
	naughtyAmericaHost         = "www.naughtyamerica.com"
	naughtyAmericaTrackingHost = "natour.naughtyamerica.com"

	naughtyAmericaVRURL      = "https://www.naughtyamerica.com/vr-porn"
	naughtyAmericaLandingURL = "https://www.naughtyamerica.com/porn"

	// The tour pagination renders its arrows as SVG icons. The "next" arrow is
	// the only one that is not a double arrow, so it can be told apart from the
	// "last page" link even though both carry rel="next".
	naughtyAmericaPaginationSelector = `ul[class=pagination] li a:has(svg.fa.fa-angle-right)`

	// Only VR tiles carry the vr-scene-item class. The general /porn listing
	// uses the same contain-img link without it, so requiring the class keeps
	// 2D scenes out if a session ever lands on the general catalogue.
	naughtyAmericaSceneItemSelector = `div[class=site-list] div[class=scene-item] a.contain-img.vr-scene-item`
)

// naughtyAmericaFilenames are the download suffixes the VR scenes use. The
// 3D/stereo ones are confirmed by the heresphere trailer API, which serves the
// same base name with _180x180_3dh, _vrdesktophd and _180_sbs.
var naughtyAmericaFilenames = []string{
	"_180x180_3dh.mp4", "_smartphonevr60.mp4", "_smartphonevr30.mp4",
	"_vrdesktopsd.mp4", "_vrdesktophd.mp4", "_180_sbs.mp4",
	"_6kvr264.mp4", "_6kvr265.mp4", "_8kvr265.mp4",
}

// newNaughtyAmericaCollector builds a collector that tolerates the NATS
// tracking redirect every first visit of a session is answered with.
func newNaughtyAmericaCollector() *colly.Collector {
	c := createCollector(naughtyAmericaHost)
	// The session bounce redirects through the NATS tracking host. Colly
	// enforces AllowedDomains on redirects too, and without that host every
	// visit dies with "Forbidden domain" before a single page is fetched.
	c.AllowedDomains = append(c.AllowedDomains, naughtyAmericaTrackingHost)
	// No response cache. The cache is shared between all collectors, so the
	// second collector's warm-up would be replayed from the first one's cached
	// response - without Set-Cookie, which leaves that collector without the
	// session cookies and turns every scene request into a bounce to /porn.
	c.CacheDir = ""
	return c
}

// warmUpNaughtyAmericaSession spends the session bounce.
//
// The first request of a session is answered with a 302 chain through
// natour.naughtyamerica.com that only exists to plant cookies, and the chain
// ends on the general /porn page no matter which URL was requested. Spending it
// on /porn keeps that landing page away from the collectors that expect the VR
// listing, and - because each collector has its own cookie jar - both
// collectors have to spend it once before they ask for the pages they want.
func warmUpNaughtyAmericaSession(c *colly.Collector) {
	if err := c.Visit(naughtyAmericaLandingURL); err != nil {
		log.Debugln("naughtyamerica: session warm-up failed:", err)
	}
}

// isNaughtyAmericaChallenge reports whether the response is the AWS WAF
// JavaScript challenge instead of page content.
//
// naughtyamerica.com begins answering automated clients with HTTP 202 once a
// client sends too many requests in a short time. The body is empty or the
// challenge page, and colly cannot solve it, so a scrape that does not notice
// this silently ingests nothing. The x-amzn-waf-action header alone is not
// enough: the WAF stamps it onto ordinary 200 responses (robots.txt, for one),
// and treating those as blocked would skip the site's last-update marker after
// a perfectly good scrape.
func isNaughtyAmericaChallenge(r *colly.Response) bool {
	if r == nil {
		return false
	}
	if r.StatusCode == http.StatusAccepted {
		return true
	}
	return len(r.Body) > 0 && bytes.Contains(r.Body, []byte("awsWafCookieDomainList"))
}

// naughtyAmericaRequestDelay returns the pause between requests. The default
// is deliberately conservative because the tour is guarded by an AWS WAF that
// challenges clients once it has seen enough requests in a short window. The
// value can be overridden without a rebuild through the collector config:
//
//	{"domain_key": "naughtyamerica-scraper",
//	 "other": [{"key": "delay-ms", "value": "8000"}]}
func naughtyAmericaRequestDelay() time.Duration {
	delay := 2 * time.Second
	for _, kv := range GetScrapeHttpConfig("naughtyamerica-scraper").Other {
		if !strings.EqualFold(strings.TrimSpace(kv.Key), "delay-ms") {
			continue
		}
		ms, err := strconv.Atoi(strings.TrimSpace(kv.Value))
		if err != nil || ms < 0 {
			log.Warnf("naughtyamerica: ignoring invalid delay-ms value %q", kv.Value)
			continue
		}
		delay = time.Duration(ms) * time.Millisecond
	}
	return delay
}

// naughtyAmericaCooldown returns how long the scraper waits before retrying a
// request that the WAF answered with a challenge. Overridable without a
// rebuild through the collector config:
//
//	{"domain_key": "naughtyamerica-scraper",
//	 "other": [{"key": "cooldown-ms", "value": "600000"}]}
func naughtyAmericaCooldown() time.Duration {
	cooldown := 5 * time.Minute
	for _, kv := range GetScrapeHttpConfig("naughtyamerica-scraper").Other {
		if !strings.EqualFold(strings.TrimSpace(kv.Key), "cooldown-ms") {
			continue
		}
		ms, err := strconv.Atoi(strings.TrimSpace(kv.Value))
		if err != nil || ms < 0 {
			log.Warnf("naughtyamerica: ignoring invalid cooldown-ms value %q", kv.Value)
			continue
		}
		cooldown = time.Duration(ms) * time.Millisecond
	}
	return cooldown
}

// parseNaughtyAmericaScene reads one scene page. The second return value is
// false when the page does not carry the start card image that every scene,
// and only scenes, have - in that case the collector was handed something that
// is not a scene page and must not be reported as one.
func parseNaughtyAmericaScene(e *colly.HTMLElement, scraperID string, siteID string) (models.ScrapedScene, bool) {
	sc := models.ScrapedScene{}
	sc.ScraperID = scraperID
	sc.SceneType = "VR"
	sc.Studio = "NaughtyAmerica"
	sc.Site = siteID
	sc.Title = ""
	sc.HomepageURL = strings.Split(e.Request.URL.String(), "?")[0]
	sc.MembersUrl = strings.Replace(sc.HomepageURL, "https://www.naughtyamerica.com/", "https://members.naughtyamerica.com/", 1)

	// Scene ID - get from URL
	tmp := strings.Split(sc.HomepageURL, "-")
	sc.SiteID = tmp[len(tmp)-1]
	sc.SceneID = slugify.Slugify(sc.Site) + "-" + sc.SiteID

	// Title
	sc.Title = strings.TrimSpace(e.ChildText(`div.scene-info a.site-title`)) + " - " + strings.TrimSpace(e.ChildText(`div.scene-info h1.scene-title`))

	// Date
	e.ForEach(`div.date-tags span.entry-date`, func(id int, e *colly.HTMLElement) {
		tmpDate, _ := goment.New(e.Text, "MMM DD, YYYY")
		sc.Released = tmpDate.Format("YYYY-MM-DD")
	})

	// Duration
	e.ForEach(`div.date-tags div.duration`, func(id int, e *colly.HTMLElement) {
		r := strings.NewReplacer("|", "", "min", "")
		tmpDuration, err := strconv.Atoi(strings.TrimSpace(r.Replace(e.Text)))
		if err == nil {
			sc.Duration = tmpDuration
		}
	})

	// trailer details
	sc.TrailerType = "heresphere"
	params := models.TrailerScrape{SceneUrl: "https://api.naughtyapi.com/heresphere/" + sc.SiteID}
	strParams, _ := json.Marshal(params)
	sc.TrailerSrc = string(strParams)

	// Filenames & Covers
	// The image path carries the site and scene codes that the download files
	// are named after: /scenes/<site>/<scene>/scene/... The three selectors are
	// the start card of the current page and the two older video elements, kept
	// for scenes that were not migrated yet.
	base := strings.Split(strings.Replace(e.ChildAttr(`img.start-card.desktop-only`, "data-srcset"), "//", "", -1), "/")
	if len(base) < 10 {
		base = strings.Split(strings.Replace(e.ChildAttr(`dl8-video`, "poster"), "//", "", -1), "/")
		if len(base) < 10 {
			base = strings.Split(strings.Replace(e.ChildAttr(`div.contain-start-card a#vr-player img`, "src"), "//", "", -1), "/")
			if len(base) < 10 {
				return sc, false
			}
		}
	}

	baseName := base[5] + base[6]
	defaultBaseName := "nam" + base[6]

	for i := range naughtyAmericaFilenames {
		sc.Filenames = append(sc.Filenames, baseName+naughtyAmericaFilenames[i], defaultBaseName+naughtyAmericaFilenames[i])
	}

	base[8] = "horizontal"
	base[9] = "1182x777c.jpg"
	sc.Covers = append(sc.Covers, "https://"+strings.Join(base, "/"))

	base[8] = "vertical"
	base[9] = "1182x1788c.jpg"
	sc.Covers = append(sc.Covers, "https://"+strings.Join(base, "/"))

	// Synopsis
	e.ForEach(`div.synopsis`, func(id int, e *colly.HTMLElement) {
		synopsis := strings.Replace(e.Text, "Synopsis", "", -1)
		sc.Synopsis = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(synopsis), ":"))
	})

	// Tags
	e.ForEach(`div.categories a.cat-tag`, func(id int, e *colly.HTMLElement) {
		sc.Tags = append(sc.Tags, e.Text)
	})

	// Cast
	sc.ActorDetails = make(map[string]models.ActorDetails)
	e.ForEach(`a.scene-title`, func(id int, e *colly.HTMLElement) {
		sc.Cast = append(sc.Cast, strings.TrimSpace(e.Text))
		sc.ActorDetails[strings.TrimSpace(e.Text)] = models.ActorDetails{Source: sc.ScraperID + " scrape", ProfileUrl: strings.SplitN(e.Request.AbsoluteURL(e.Attr("href")), "?", 2)[0]}
	})

	return sc, true
}

func NaughtyAmericaVR(wg *models.ScrapeWG, updateSite bool, knownScenes []string, out chan<- models.ScrapedScene, singleSceneURL string, singeScrapeAdditionalInfo string, limitScraping bool) error {
	defer wg.Done()
	scraperID := "naughtyamericavr"
	siteID := "NaughtyAmerica VR"
	logScrapeStart(scraperID, siteID)

	sceneCollector := newNaughtyAmericaCollector()
	siteCollector := newNaughtyAmericaCollector()

	// The tour sits behind an AWS WAF that starts answering a client with a
	// JavaScript challenge once it has seen enough requests in a short window,
	// and a first full scrape is well over a thousand requests. Unless a rate
	// limit is configured for the site, pace the requests; the pace is
	// tuneable without a rebuild through the collector config, because the
	// right value depends on how aggressively the WAF is configured:
	//
	//   {"other": [{"key": "delay-ms", "value": "8000"}]}
	//
	if GetRateLimiter(naughtyAmericaHost) == nil {
		delay := naughtyAmericaRequestDelay()
		for _, c := range []*colly.Collector{sceneCollector, siteCollector} {
			if err := c.Limit(&colly.LimitRule{
				DomainGlob:  "*",
				Delay:       delay,
				RandomDelay: delay / 2,
			}); err != nil {
				log.Debugln("naughtyamerica: could not set request delay:", err)
			}
		}
	}

	// The WAF challenges individual requests rather than locking the client
	// out: a challenged listing page is regularly followed by scene pages that
	// still load. So a challenge is not fatal - once a few come in a row the
	// site's rate window is full, and waiting it out is enough. The challenged
	// request is then repeated, which keeps the pagination chain intact; only
	// when the retries are exhausted is the scrape given up on.
	const maxConsecutiveChallenges = 3
	const maxChallengeRetries = 2

	cooldown := naughtyAmericaCooldown()

	var blocked, challenges int32
	defer func() {
		// A blocked scrape has no updates to report, so do not move the site's
		// last-update marker forward.
		if atomic.LoadInt32(&blocked) == 0 && updateSite {
			updateSiteLastUpdate(scraperID)
		}
		logScrapeFinished(scraperID, siteID)
	}()

	watchChallenge := func(r *colly.Response) {
		if !isNaughtyAmericaChallenge(r) {
			if r.StatusCode == http.StatusOK {
				atomic.StoreInt32(&challenges, 0)
			}
			return
		}
		if atomic.AddInt32(&challenges, 1) < maxConsecutiveChallenges {
			log.Warnln("naughtyamerica.com answered with an AWS WAF JavaScript challenge (HTTP 202); carrying on")
			return
		}

		retries := 0
		if v := r.Ctx.GetAny("na-waf-retries"); v != nil {
			retries, _ = v.(int)
		}
		if retries >= maxChallengeRetries {
			if atomic.CompareAndSwapInt32(&blocked, 0, 1) {
				log.Error("naughtyamerica.com keeps answering with an AWS WAF JavaScript challenge (HTTP 202) " +
					"and the scrape cannot continue. Retry later, add the cookies of a browser session " +
					"to the 'naughtyamerica-scraper' collector config under Options -> Advanced -> " +
					"Headers/Cookies, or raise its cooldown-ms value.")
			}
			return
		}

		r.Ctx.Put("na-waf-retries", retries+1)
		atomic.StoreInt32(&challenges, 0)
		log.Warnf("naughtyamerica.com is challenging requests (HTTP 202); pausing %s before retrying %s",
			cooldown, r.Request.URL)
		time.Sleep(cooldown)
		if err := r.Request.Retry(); err != nil {
			log.Debugln("naughtyamerica: retry after challenge failed:", err)
		}
	}
	sceneCollector.OnResponse(watchChallenge)
	siteCollector.OnResponse(watchChallenge)

	// Register the scene handler before the pagination handler on purpose:
	// colly runs the callbacks of one response in registration order, so this
	// scrapes a page's scenes before it asks for the next page. The other
	// order produced bursts of back-to-back listing requests, which is what
	// trips the WAF.
	siteCollector.OnHTML(naughtyAmericaSceneItemSelector, func(e *colly.HTMLElement) {
		// Once the WAF has challenged us, further scene pages cannot be read.
		// Stop walking the listing instead of asking a blocking site another
		// thousand times; a new scrape with fresh cookies starts over.
		if atomic.LoadInt32(&blocked) != 0 {
			return
		}
		sceneURL := strings.Split(e.Request.AbsoluteURL(e.Attr("href")), "?")[0]

		// If scene exist in database, there's no need to scrape
		if !funk.ContainsString(knownScenes, sceneURL) {
			sceneCollector.Visit(sceneURL)
		}
	})

	sceneCollector.OnHTML(`html`, func(e *colly.HTMLElement) {
		// The session warm-up and any redirected landing page is not a scene.
		if !strings.Contains(e.Request.URL.Path, "/scene/") {
			return
		}
		sc, ok := parseNaughtyAmericaScene(e, scraperID, siteID)
		if !ok {
			return
		}
		out <- sc
	})

	siteCollector.OnHTML(naughtyAmericaPaginationSelector, func(e *colly.HTMLElement) {
		if limitScraping || atomic.LoadInt32(&blocked) != 0 {
			return
		}
		pageURL := e.Request.AbsoluteURL(e.Attr("href"))
		// A session that was bounced to the general catalogue offers /porn
		// pagination; never walk that with this scraper.
		if !strings.Contains(pageURL, "/vr-porn") {
			return
		}
		siteCollector.Visit(pageURL)
	})

	if singleSceneURL != "" {
		warmUpNaughtyAmericaSession(sceneCollector)
		sceneCollector.Visit(singleSceneURL)
	} else {
		warmUpNaughtyAmericaSession(siteCollector)
		warmUpNaughtyAmericaSession(sceneCollector)
		siteCollector.Visit(naughtyAmericaVRURL)
	}

	return nil
}

func init() {
	registerScraper("naughtyamericavr", "NaughtyAmerica VR", "https://mcdn.vrporn.com/files/20170718100937/naughtyamericavr-vr-porn-studio-vrporn.com-virtual-reality.png", "naughtyamerica.com", NaughtyAmericaVR)
}
