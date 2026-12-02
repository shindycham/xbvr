// Package blowvr implements full-video downloads for blowvr.com from inside
// xbvr.
//
// The site is part of the VRBangers network and shares its JSON content API.
// Public scene metadata comes from content.blowvr.com without credentials, but
// the download links in that payload are only filled in for a paid session.
// xbvr therefore reads the user's blowvr.com cookies - from a collector config
// (Options -> Advanced) or a local Firefox profile:
//
//	GET  https://content.blowvr.com/api/content/v1/videos/{slug}
//	GET  https://blowvr.com/video/{slug}/          (trial fallback)
//	POST https://blowvr.com/api/account/download?url={file}
//	GET  {file}
//
// Trial accounts get no download list from the API, so the same signed links
// are read out of the logged-in scene page, where the site's own player finds
// them. A URL the user copies from the browser can also be downloaded directly.
//
// The POST mirrors the site's own can-download check: it enforces the daily
// limit and is the step that rejects trial accounts. It is still sent, but a
// refusal no longer aborts the transfer: the signed URL works either way.
package blowvr

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/xbapps/xbvr/pkg/config"
	"github.com/xbapps/xbvr/pkg/firefoxcookies"
	"github.com/xbapps/xbvr/pkg/models"
)

const (
	// DefaultCookieConfigKey is the collector-config key users edit in
	// Options -> Advanced to paste their blowvr.com cookies.
	DefaultCookieConfigKey = "blowvr.com-downloader"

	// UserAgent must match the browser that produced the session cookies, so
	// Cloudflare does not treat the request as a different client.
	UserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:135.0) " +
		"Gecko/20100101 Firefox/135.0"

	cookieDomain = "blowvr.com"
)

// siteBase is a variable so tests can point the account check at a local server.
var siteBase = "https://blowvr.com"

// scriptBase hosts the toy scripts; a variable so tests can point it at a
// local server.
var scriptBase = "https://mov.blowvr.com"

// apiBase and jarFn are variables so tests can point the provider at a local
// server and a fixed cookie jar.
var (
	apiBase = "https://content.blowvr.com/api/content/v1"
	jarFn   = Jar
)

// Rendition is one downloadable quality.
type Rendition struct {
	Provider string `json:"provider"`
	Codec    string `json:"codec"`
	Quality  string `json:"quality"` // display label, e.g. "8K"
	Height   int    `json:"height"`
	Width    int    `json:"width"`
	Size     int64  `json:"size"`
	URL      string `json:"url"`
}

// CookieConfigKey returns the configured collector-config key.
func CookieConfigKey() string {
	key := strings.TrimSpace(config.Config.BlowVRDownloader.CookieConfigKey)
	if key == "" {
		return DefaultCookieConfigKey
	}
	return key
}

type configCookie struct {
	Name   string `json:"name"`
	Key    string `json:"key"`
	Value  string `json:"value"`
	Domain string `json:"domain"`
	Path   string `json:"path"`
	Host   string `json:"host"`
}

type collectorConfig struct {
	Headers []configCookie `json:"headers"`
	Cookies []configCookie `json:"cookies"`
}

// readCollectorConfig reads the collector config without importing pkg/scrape,
// which would create an import cycle (the scraper imports this package).
func readCollectorConfig() collectorConfig {
	db, _ := models.GetCommonDB()
	if db == nil {
		return collectorConfig{}
	}
	var kv models.KV
	kv.Key = CookieConfigKey()
	db.Find(&kv)
	if kv.Value == "" {
		return collectorConfig{}
	}

	var parsed collectorConfig
	if err := json.Unmarshal([]byte(kv.Value), &parsed); err != nil {
		return collectorConfig{}
	}
	return parsed
}

func configCookies() []configCookie {
	return readCollectorConfig().Cookies
}

// configHeaders lets a user override the user-agent or add site headers, the
// same way the collector config does for scraping.
func configHeaders() map[string]string {
	headers := map[string]string{}
	for _, h := range readCollectorConfig().Headers {
		name := strings.TrimSpace(firstNonEmpty(h.Name, h.Key))
		if name != "" && h.Value != "" {
			headers[name] = h.Value
		}
	}
	return headers
}

// Jar returns the blowvr.com cookie jar from config first, then Firefox.
func Jar() (map[string]string, error) {
	jar := map[string]string{}
	for _, c := range configCookies() {
		if strings.TrimSpace(c.Name) != "" && c.Value != "" {
			jar[c.Name] = c.Value
		}
	}
	if len(jar) > 0 {
		return jar, nil
	}

	if !config.Config.BlowVRDownloader.UseFirefoxCookies {
		return nil, fmt.Errorf("no blowvr.com cookies configured")
	}
	ffJar, _, err := firefoxcookies.Jar(cookieDomain)
	if err != nil {
		return nil, err
	}
	if len(ffJar) == 0 {
		return nil, fmt.Errorf("no blowvr.com cookies found in the Firefox profile")
	}
	return ffJar, nil
}

// CookieSource reports where the cookies would come from, for the options UI:
// "config", "firefox" or "none".
func CookieSource() string {
	if len(configCookies()) > 0 {
		return "config"
	}
	if config.Config.BlowVRDownloader.UseFirefoxCookies {
		if jar, _, err := firefoxcookies.Jar(cookieDomain); err == nil && len(jar) > 0 {
			return "firefox"
		}
	}
	return "none"
}

// CookieHeader builds a Cookie header value for blowvr.com.
func CookieHeader() (string, error) {
	jar, err := Jar()
	if err != nil {
		return "", err
	}
	return cookieHeader(jar), nil
}

func cookieHeader(jar map[string]string) string {
	parts := make([]string, 0, len(jar))
	for name, value := range jar {
		parts = append(parts, name+"="+value)
	}
	sort.Strings(parts)
	return strings.Join(parts, "; ")
}

var httpClient = &http.Client{Timeout: 60 * time.Second}

// accountClient does not follow redirects: an unauthenticated account request
// is answered with a 302 to /404, and following it would turn "not logged in"
// into a plain 404 that looks like a moved endpoint.
var accountClient = &http.Client{
	Timeout: 60 * time.Second,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func newAPIRequest(method, path string) (*http.Request, error) {
	req, err := http.NewRequest(method, path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Referer", siteBase+"/")
	req.Header.Set("Origin", siteBase)
	for name, value := range configHeaders() {
		req.Header.Set(name, value)
	}

	jar, err := jarFn()
	if err != nil {
		return nil, err
	}
	for name, value := range jar {
		req.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	// Laravel's axios sends the XSRF cookie back as a header on state-changing
	// requests; without it the account endpoints answer 419.
	if token := jar["XSRF-TOKEN"]; token != "" {
		if decoded, err := url.QueryUnescape(token); err == nil {
			req.Header.Set("X-XSRF-TOKEN", decoded)
		} else {
			req.Header.Set("X-XSRF-TOKEN", token)
		}
	}
	return req, nil
}

// --------------------------------------------------------------------------- //
// Scene parsing
// --------------------------------------------------------------------------- //

var slugRE = regexp.MustCompile(`/(?:video|embed)/([^/?#]+)`)

// SceneSlug extracts the blowvr slug from a scene URL.
func SceneSlug(scene models.Scene) (string, error) {
	if m := slugRE.FindStringSubmatch(scene.SceneURL); m != nil {
		return m[1], nil
	}
	return "", fmt.Errorf("could not determine blowvr slug for scene %q", scene.SceneID)
}

// IsScene reports whether a scene originates from blowvr.com.
func IsScene(scene models.Scene) bool {
	if strings.Contains(strings.ToLower(scene.SceneURL), "blowvr.com") {
		return true
	}
	return strings.HasPrefix(scene.SceneID, "blowvr-")
}

type apiSource struct {
	URL     string `json:"url"`
	Src     string `json:"src"`
	Quality string `json:"quality"`
	Label   string `json:"label"`
	Size    string `json:"size"`
}

type apiFile struct {
	QualityKey string `json:"qualityKey"`
	FileSize   int64  `json:"fileSize"`
}

type apiResponse struct {
	Status struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"status"`
	Data struct {
		Item struct {
			ID     string `json:"id"`
			Slug   string `json:"slug"`
			Title  string `json:"title"`
			Poster struct {
				Permalink string `json:"permalink"`
			} `json:"poster"`
			VideoFiles []apiFile `json:"videoFiles"`
			// downLoadVideoListForFront is the field the site's own download
			// dialog iterates over; the odd casing is the API's, not ours.
			DownLoadVideoListForFront []apiSource `json:"downLoadVideoListForFront"`
			VideoPlayerSources        struct {
				Full []apiSource `json:"full"`
			} `json:"videoPlayerSources"`
		} `json:"item"`
	} `json:"data"`
}

// GetRenditions returns the downloadable full-video qualities for a scene.
func GetRenditions(scene models.Scene) ([]Rendition, error) {
	slug, err := SceneSlug(scene)
	if err != nil {
		return nil, err
	}

	req, err := newAPIRequest(http.MethodGet, apiBase+"/videos/"+url.PathEscape(slug))
	if err != nil {
		return nil, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("blowvr returned HTTP %d for scene %q", resp.StatusCode, slug)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("could not read the blowvr response: %w", err)
	}
	var parsed apiResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("could not read the blowvr response: %w", err)
	}

	item := parsed.Data.Item
	sizes := map[string]int64{}
	for _, f := range item.VideoFiles {
		sizes[f.QualityKey] = f.FileSize
	}

	out := renditionsFrom(item.DownLoadVideoListForFront, sizes)
	if len(out) == 0 {
		// The field's casing is the API's own oddity; match it loosely so a
		// rename to downloadVideoListForFront does not silently disable the
		// provider.
		out = renditionsFrom(findDownloadList(raw), sizes)
	}
	if len(out) == 0 {
		// Some payloads expose the same files under videoPlayerSources instead.
		out = renditionsFrom(item.VideoPlayerSources.Full, sizes)
	}
	if len(out) == 0 {
		// The content API omits the download list for trial sessions, but the
		// logged-in scene page embeds it in its Nuxt payload. Read the page as
		// a last resort so trial users get the qualities automatically.
		if raw, err := fetchScenePage(slug); err == nil {
			out = renditionsFromPage(raw, slug, sizes)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("blowvr returned no download links for %q. Open blowvr.com in your browser and log in, then update the cookies in Options -> BlowVR Downloader. Trial accounts can stream but not download: copy a video URL from the browser's developer console and paste it into the download dialog", slug)
	}

	return out, nil
}

// fetchScenePage downloads the public scene page. With the session cookies it
// carries the same signed download list the site's own player uses.
func fetchScenePage(slug string) ([]byte, error) {
	req, err := newAPIRequest(http.MethodGet, siteBase+"/video/"+url.PathEscape(slug)+"/")
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("blowvr returned HTTP %d for the scene page", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

var pageVideoURLRE = regexp.MustCompile(`https?://[^"'\s\\<>]+`)

// renditionsFromPage pulls the signed MP4 URLs out of the page's Nuxt payload.
// The payload escapes slashes and ampersands as \u002F and \u0026, so they are
// decoded first. Trailer and preview files are skipped; only the full videos
// that carry the scene slug and a known quality survive.
func renditionsFromPage(raw []byte, slug string, sizes map[string]int64) []Rendition {
	text := strings.NewReplacer(
		// The Nuxt payload is JSON inside a script, so an escape may arrive
		// with a doubled backslash; plain HTML attributes use a single one.
		`\\u002F`, "/", `\\u002f`, "/",
		`\\u0026`, "&", `\\u003D`, "=", `\\u003d`, "=",
		`\u002F`, "/", `\u002f`, "/",
		`\u0026`, "&", `\u003D`, "=", `\u003d`, "=",
		`\/`, "/",
	).Replace(string(raw))

	slug = strings.ToLower(slug)
	slugUnderscore := strings.ReplaceAll(slug, "-", "_")
	var out []Rendition
	seen := map[string]bool{}
	for _, u := range pageVideoURLRE.FindAllString(text, -1) {
		if !strings.Contains(u, ".mp4?") && !strings.Contains(u, ".mp4") {
			continue
		}
		lowerURL := strings.ToLower(u)
		if (!strings.Contains(lowerURL, slug) && !strings.Contains(lowerURL, slugUnderscore)) ||
			strings.Contains(lowerURL, "_trailer_") {
			continue
		}
		quality := QualityFromURL(u)
		if quality == "" {
			continue
		}
		key := strings.ToLower(quality)
		if seen[key] {
			continue
		}
		seen[key] = true

		out = append(out, Rendition{
			Provider: "blowvr",
			Codec:    "h264",
			Quality:  quality,
			Height:   HeightFromQuality(quality),
			Size:     sizeForQuality(sizes, quality),
			URL:      u,
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Height > out[j].Height })
	return out
}

// sizeForQuality finds the file size the API reported for a quality label
// ("8K") in the quality-keyed map ("8K_180x180_3dh").
func sizeForQuality(sizes map[string]int64, quality string) int64 {
	prefix := strings.ToLower(quality) + "_"
	for key, size := range sizes {
		if strings.HasPrefix(strings.ToLower(key), prefix) {
			return size
		}
	}
	return 0
}

// findDownloadList looks for any array field under data.item whose name reads
// like a download list, regardless of casing.
func findDownloadList(raw []byte) []apiSource {
	var envelope struct {
		Data struct {
			Item map[string]json.RawMessage `json:"item"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil
	}
	for key, value := range envelope.Data.Item {
		name := strings.ToLower(key)
		if !strings.Contains(name, "download") || !strings.Contains(name, "list") {
			continue
		}
		var list []apiSource
		if err := json.Unmarshal(value, &list); err == nil && len(list) > 0 {
			return list
		}
	}
	return nil
}

func renditionsFrom(sources []apiSource, sizes map[string]int64) []Rendition {
	var out []Rendition
	seen := map[string]bool{}
	for _, s := range sources {
		u := strings.TrimSpace(s.URL)
		if u == "" {
			u = strings.TrimSpace(s.Src)
		}
		if u == "" {
			continue
		}
		quality := QualityLabel(firstNonEmpty(s.Label, s.Quality))
		if quality == "" {
			continue
		}
		key := strings.ToLower(quality)
		if seen[key] {
			continue
		}
		seen[key] = true

		size := sizes[firstNonEmpty(s.Quality, s.Label)]
		if size == 0 {
			size = parseSize(s.Size)
		}

		out = append(out, Rendition{
			Provider: "blowvr",
			Codec:    "h264",
			Quality:  quality,
			Height:   HeightFromQuality(quality),
			Size:     size,
			URL:      u,
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Height > out[j].Height })
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// QualityLabel turns an API quality key ("8K_180x180_3dh") or a display label
// into the short label the download dialog shows ("8K").
func QualityLabel(q string) string {
	q = strings.TrimSpace(q)
	if i := strings.Index(q, "_"); i > 0 {
		q = q[:i]
	}
	if i := strings.IndexAny(q, " \t"); i > 0 {
		q = q[:i]
	}
	return strings.ToUpper(q)
}

var qualityInURLRE = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(8k|6k|5k|4k|3k|2k|uhd|hq|hd)(?:[^a-z0-9]|$)`)

// QualityFromURL guesses the quality label from a video URL copied out of the
// browser's developer console. It returns "" when the URL carries no known
// quality, in which case the caller should use a neutral label.
func QualityFromURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	path := parsed.Path
	if unescaped, err := url.PathUnescape(path); err == nil {
		path = unescaped
	}

	best := ""
	bestHeight := -1
	for _, match := range qualityInURLRE.FindAllStringSubmatch(path, -1) {
		label := QualityLabel(match[1])
		if height := HeightFromQuality(label); height > bestHeight {
			best, bestHeight = label, height
		}
	}
	return best
}

// HeightFromQuality maps the site's quality labels to a per-eye height used by
// xbvr for sorting and filenames.
func HeightFromQuality(q string) int {
	switch strings.ToUpper(strings.TrimSpace(q)) {
	case "8K":
		return 4320
	case "6K":
		return 3240
	case "5K":
		return 2700
	case "4K":
		return 2160
	case "3K":
		return 1620
	case "2K":
		return 1440
	}
	return 0
}

// parseSize reads the human-readable size the download list carries ("3.76 GB").
func parseSize(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	fields := strings.Fields(s)
	if len(fields) != 2 {
		return 0
	}
	value, err := strconv.ParseFloat(strings.ReplaceAll(fields[0], ",", "."), 64)
	if err != nil {
		return 0
	}
	multiplier := float64(0)
	switch strings.ToUpper(strings.TrimSuffix(fields[1], "B")) {
	case "K", "KI":
		multiplier = 1 << 10
	case "M", "MI":
		multiplier = 1 << 20
	case "G", "GI":
		multiplier = 1 << 30
	case "T", "TI":
		multiplier = 1 << 40
	case "", "B":
		multiplier = 1
	}
	return int64(value * multiplier)
}

// --------------------------------------------------------------------------- //
// Authentication check
// --------------------------------------------------------------------------- //

// authorizeDownload mirrors the site's own can-download call. The account
// endpoint enforces the daily limit and rejects trial accounts with a 403 and
// a message worth showing to the user.
func authorizeDownload(fileURL string) error {
	endpoint := siteBase + "/api/account/download?url=" + url.QueryEscape(fileURL)

	req, err := newAPIRequest(http.MethodPost, endpoint)
	if err != nil {
		return err
	}
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Content-Type", "application/json")
	// The site posts an empty JSON object, not an empty body.
	req.Body = io.NopCloser(strings.NewReader("{}"))
	req.ContentLength = 2

	resp, err := accountClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusNoContent:
		return nil
	case http.StatusForbidden:
		return fmt.Errorf("blowvr refused the download: %s", accountMessage(resp.Body))
	case http.StatusUnauthorized, http.StatusFound, http.StatusSeeOther:
		return fmt.Errorf("the blowvr session is not logged in; refresh the cookies in Options -> BlowVR Downloader")
	case http.StatusUnprocessableEntity, 419:
		return fmt.Errorf("blowvr rejected the session token (HTTP %d). Log in to blowvr.com again and update the cookies in Options -> BlowVR Downloader", resp.StatusCode)
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		// The check endpoint may move; the file URL is usually still valid.
		return nil
	default:
		return fmt.Errorf("blowvr answered HTTP %d when authorising the download", resp.StatusCode)
	}
}

// accountMessage extracts the human-readable reason from an account endpoint
// error body, which the site returns as {"msg": "..."} or {"message": "..."}.
func accountMessage(body io.Reader) string {
	raw, _ := io.ReadAll(io.LimitReader(body, 4096))
	var parsed struct {
		Msg     string `json:"msg"`
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(raw, &parsed); err == nil {
		if msg := firstNonEmpty(parsed.Msg, parsed.Message, parsed.Error); msg != "" {
			return msg
		}
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return "no reason given"
	}
	if len(text) > 200 {
		text = text[:200]
	}
	return text
}
