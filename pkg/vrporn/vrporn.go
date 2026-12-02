// Package vrporn implements full-video downloads for vrporn.com from inside
// xbvr.
//
// VRPorn.com is a membership site. Its public content API exposes only the
// trailer downloads, while a logged-in member receives the full-length files
// under sourcesDownload.paid. xbvr therefore reads the user's vrporn.com
// cookies - from a collector config (Options -> Advanced) or a local Firefox
// profile - and asks the same content endpoint the site's own download dialog
// uses:
//
//	GET  https://vrporn.com/proxy/api/content/v1/post/{slug}
//	POST https://vrporn.com/proxy-user/api/v1/auth/refresh-token?refresh_token=...
//
// The content API rejects a bad Authorization header with a 401, so the header
// is only sent when a usable access token is available. No separate
// authorisation call is needed: the site's download button opens the file URL
// from sourcesDownload directly, and the CDN serves it to the signed-in
// member.
package vrporn

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/xbapps/xbvr/pkg/config"
	"github.com/xbapps/xbvr/pkg/firefoxcookies"
	"github.com/xbapps/xbvr/pkg/models"
)

const (
	// DefaultCookieConfigKey is the collector-config key users edit in
	// Options -> Advanced to paste their vrporn.com cookies.
	DefaultCookieConfigKey = "vrporn.com-downloader"

	// UserAgent must match the browser that produced the session cookies, so
	// Cloudflare does not treat the request as a different client.
	UserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:135.0) " +
		"Gecko/20100101 Firefox/135.0"

	cookieDomain = "vrporn.com"
)

// siteBase, apiBase and userAPIBase are variables so tests can point the
// provider at a local server. jarFn is overridable for the same reason.
var (
	siteBase    = "https://vrporn.com"
	apiBase     = "https://vrporn.com/proxy/api/content/v1"
	userAPIBase = "https://vrporn.com/proxy-user/api"
	jarFn       = Jar
	httpClient  = &http.Client{Timeout: 60 * time.Second}
)

// Rendition is one downloadable quality.
type Rendition struct {
	Provider string `json:"provider"`
	Codec    string `json:"codec"`
	Quality  string `json:"quality"` // display label, e.g. "6K"
	Height   int    `json:"height"`
	Width    int    `json:"width"`
	Size     int64  `json:"size"`
	URL      string `json:"url"`
}

// CookieConfigKey returns the configured collector-config key.
func CookieConfigKey() string {
	key := strings.TrimSpace(config.Config.VRPornDownloader.CookieConfigKey)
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

// Jar returns the vrporn.com cookie jar from config first, then Firefox.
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

	if !config.Config.VRPornDownloader.UseFirefoxCookies {
		return nil, fmt.Errorf("no vrporn.com cookies configured")
	}
	ffJar, _, err := firefoxcookies.Jar(cookieDomain)
	if err != nil {
		return nil, err
	}
	if len(ffJar) == 0 {
		return nil, fmt.Errorf("no vrporn.com cookies found in the Firefox profile")
	}
	return ffJar, nil
}

// CookieSource reports where the session would come from, for the options UI:
// "config", "token", "firefox" or "none".
func CookieSource() string {
	if len(configCookies()) > 0 {
		return "config"
	}
	if config.Config.VRPornDownloader.AutoRefreshToken &&
		strings.TrimSpace(config.Config.VRPornDownloader.RefreshToken) != "" {
		return "token"
	}
	if !config.Config.VRPornDownloader.UseFirefoxCookies {
		return "none"
	}
	if jar, err := Jar(); err == nil && len(jar) > 0 {
		return "firefox"
	}
	return "none"
}

// CookieHeader builds a Cookie header value for vrporn.com.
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

// --------------------------------------------------------------------------- //
// Scene parsing
// --------------------------------------------------------------------------- //

var slugRE = regexp.MustCompile(`(?i)vrporn\.com/([^/?#]+)`)

// SceneSlug extracts the vrporn slug from a scene URL.
func SceneSlug(scene models.Scene) (string, error) {
	if m := slugRE.FindStringSubmatch(scene.SceneURL); m != nil {
		slug := m[1]
		switch strings.ToLower(slug) {
		case "studio", "studios", "video", "tag", "tags", "pornstars", "model",
			"models", "search", "vr-porn", "login", "signup":
			// Not a scene page; fall through to the error below.
		default:
			return slug, nil
		}
	}
	return "", fmt.Errorf("could not determine vrporn slug for scene %q", scene.SceneID)
}

// IsScene reports whether a scene originates from vrporn.com.
func IsScene(scene models.Scene) bool {
	if strings.Contains(strings.ToLower(scene.SceneURL), "vrporn.com") {
		return true
	}
	return strings.HasPrefix(scene.SceneID, "vrporn-")
}

// apiSource is one entry of a sourcesDownload group.
type apiSource struct {
	Name   string `json:"name"`
	Title  string `json:"title"`
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Length int64  `json:"length"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// apiItem is the subset of the content API's video item used for downloads.
type apiItem struct {
	ID              string                          `json:"id"`
	Slug            string                          `json:"slug"`
	Name            string                          `json:"name"`
	Time            int64                           `json:"time"`
	PaidTime        int64                           `json:"paidTime"`
	IsFreeVideo     bool                            `json:"isFreeVideo"`
	IsHideDownload  bool                            `json:"isHideDownload"`
	SourcesDownload map[string]map[string]apiSource `json:"sourcesDownload"`
}

type apiResponse struct {
	Status struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"status"`
	Data struct {
		Item apiItem `json:"item"`
	} `json:"data"`
}

// GetRenditions returns the downloadable full-video qualities for a scene.
//
// A free account only receives the trailer under sourcesDownload.free, so the
// free group is accepted only when the site marks the scene itself as free or
// when the file is as long as the full video. Otherwise the user is told to log
// in rather than silently downloading a preview.
func GetRenditions(scene models.Scene) ([]Rendition, error) {
	slug, err := SceneSlug(scene)
	if err != nil {
		return nil, err
	}

	token, authErr := currentAccessToken()
	item, err := fetchItem(slug, &token)
	if err != nil {
		return nil, err
	}

	out, err := renditionsFromItem(item, token)
	if err != nil {
		if authErr != nil {
			// The refresh failed before the request, so a trailer-only answer
			// is explained by that failure rather than just by a missing login.
			return nil, fmt.Errorf("%w (session refresh failed: %v)", err, authErr)
		}
		return nil, err
	}
	return out, nil
}

// fetchItem loads the scene from the content API, retrying once with a
// refreshed (or no) access token when the API rejects the one we sent.
func fetchItem(slug string, token *string) (apiItem, error) {
	item, status, err := doFetchItem(slug, *token)
	if err != nil {
		return apiItem{}, err
	}
	if status == http.StatusUnauthorized && *token != "" {
		// The API rejected a token we believed usable. Try to refresh when the
		// user enabled automatic refresh; otherwise retry anonymously so the
		// caller can explain that the session expired instead of reporting a
		// bare 401.
		if config.Config.VRPornDownloader.AutoRefreshToken {
			if refreshed, rerr := forceRefreshToken(); rerr == nil && refreshed != "" {
				*token = refreshed
				item, status, err = doFetchItem(slug, refreshed)
				if err != nil {
					return apiItem{}, err
				}
			}
		}
		if status == http.StatusUnauthorized {
			clearCachedToken()
			*token = ""
			item, status, err = doFetchItem(slug, "")
			if err != nil {
				return apiItem{}, err
			}
		}
	}

	switch status {
	case http.StatusOK:
		return item, nil
	case http.StatusUnauthorized:
		return apiItem{}, fmt.Errorf("vrporn rejected the session (HTTP 401). Log in to vrporn.com and update the cookies in Options -> VRPorn Downloader")
	case http.StatusForbidden:
		return apiItem{}, fmt.Errorf("vrporn blocked the request (HTTP 403); the cookies may be incomplete or Cloudflare rejected the client")
	case http.StatusNotFound:
		return apiItem{}, fmt.Errorf("vrporn does not know the scene %q", slug)
	default:
		return apiItem{}, fmt.Errorf("vrporn returned HTTP %d for scene %q", status, slug)
	}
}

func doFetchItem(slug, token string) (apiItem, int, error) {
	req, err := newAPIRequest(http.MethodGet, apiBase+"/post/"+url.PathEscape(slug), token)
	if err != nil {
		return apiItem{}, 0, err
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return apiItem{}, 0, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return apiItem{}, resp.StatusCode, fmt.Errorf("could not read the vrporn response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return apiItem{}, resp.StatusCode, nil
	}

	var parsed apiResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return apiItem{}, resp.StatusCode, fmt.Errorf("could not read the vrporn response: %w", err)
	}
	if parsed.Status.Code != 1 {
		message := strings.TrimSpace(parsed.Status.Message)
		if message == "" {
			message = "unexpected response"
		}
		return apiItem{}, resp.StatusCode, fmt.Errorf("vrporn returned %q", message)
	}
	return parsed.Data.Item, resp.StatusCode, nil
}

// newAPIRequest builds a request carrying the session cookies, an optional
// bearer token and any headers the user configured.
func newAPIRequest(method, endpoint, token string) (*http.Request, error) {
	req, err := http.NewRequest(method, endpoint, nil)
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
	if jar, err := jarFn(); err == nil {
		for name, value := range jar {
			req.AddCookie(&http.Cookie{Name: name, Value: value})
		}
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req, nil
}

// renditionsFromItem picks the full-video group and converts it to renditions.
func renditionsFromItem(item apiItem, token string) ([]Rendition, error) {
	if item.IsHideDownload {
		return nil, fmt.Errorf("the site does not offer downloads for this scene")
	}

	group, sources := downloadGroup(item.SourcesDownload)
	if group == "" || len(sources) == 0 {
		return nil, fmt.Errorf("vrporn returned no download links. Log in to vrporn.com with an active subscription and update the cookies in Options -> VRPorn Downloader")
	}

	if group != "free" && subscriptionExpired(token) {
		return nil, fmt.Errorf("your vrporn.com subscription is not active, so only the free trailer is available. Renew it or use a different account in Options -> VRPorn Downloader")
	}

	if group == "free" && !item.IsFreeVideo && !isFullLength(item, sources) {
		return nil, fmt.Errorf("vrporn returned only the free trailer. Log in to vrporn.com with an active subscription and update the cookies in Options -> VRPorn Downloader; if the session has expired, enable automatic refresh there. Trial and expired accounts can stream but not download full videos")
	}

	out := make([]Rendition, 0, len(sources))
	seen := map[string]bool{}
	for _, key := range sortedKeys(sources) {
		s := sources[key]
		u := absoluteURL(s.Path)
		if u == "" {
			continue
		}
		quality := QualityLabel(firstNonEmpty(s.Name, key))
		if quality == "" || seen[quality] {
			continue
		}
		seen[quality] = true

		out = append(out, Rendition{
			Provider: "vrporn",
			Codec:    "h264",
			Quality:  quality,
			Height:   HeightFromQuality(quality),
			Width:    s.Width,
			Size:     s.Size,
			URL:      u,
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("vrporn returned no usable download links for this scene")
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Height == out[j].Height {
			return out[i].Quality < out[j].Quality
		}
		return out[i].Height < out[j].Height
	})
	return out, nil
}

// downloadGroup returns the full-video group when one is present. "paid" wins;
// otherwise any non-free group is treated as the full-video list, so a renamed
// group (for example "premium") keeps working. The free group is the fallback.
func downloadGroup(groups map[string]map[string]apiSource) (string, map[string]apiSource) {
	if paid, ok := groups["paid"]; ok && len(paid) > 0 {
		return "paid", paid
	}

	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if name == "free" || len(groups[name]) == 0 {
			continue
		}
		return name, groups[name]
	}
	if free, ok := groups["free"]; ok && len(free) > 0 {
		return "free", free
	}
	return "", nil
}

// isFullLength reports whether the free files are as long as the scene itself.
// A trailer is typically a few minutes while the full video is much longer.
func isFullLength(item apiItem, sources map[string]apiSource) bool {
	full := item.PaidTime
	if full == 0 {
		full = item.Time
	}
	if full <= 0 {
		return false
	}
	var longest int64
	for _, s := range sources {
		if s.Length > longest {
			longest = s.Length
		}
	}
	// Allow a small slack for rounding differences between the fields.
	return longest > 0 && longest >= full-2
}

func sortedKeys[T any](m map[string]T) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func absoluteURL(u string) string {
	u = strings.TrimSpace(u)
	switch {
	case u == "":
		return ""
	case strings.HasPrefix(u, "//"):
		return "https:" + u
	case strings.HasPrefix(u, "/"):
		return siteBase + u
	default:
		return u
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// QualityLabel turns an API source name ("4k") or a display label into the
// short label the download dialog shows ("4K"). HQ is shown as 2K, matching
// the vrporn.com download dialog.
func QualityLabel(name string) string {
	q := strings.ToLower(strings.TrimSpace(name))
	switch {
	case q == "":
		return ""
	case strings.Contains(q, "8k"):
		return "8K"
	case strings.Contains(q, "6k"):
		return "6K"
	case strings.Contains(q, "5k"):
		return "5K"
	case strings.Contains(q, "4k"):
		return "4K"
	case strings.Contains(q, "3k"):
		return "3K"
	case strings.Contains(q, "2k"):
		return "2K"
	case q == "uhd":
		return "4K"
	case q == "hq":
		return "2K"
	case q == "hd":
		return "HD"
	case q == "sd":
		return "SD"
	}
	return strings.ToUpper(q)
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
	case "HD":
		return 1080
	case "SD":
		return 1080
	}
	return 0
}
