package vrporn

import (
	"context"
	"fmt"

	"github.com/xbapps/xbvr/pkg/downloadfile"
)

// downloadHeaders builds the headers the CDN expects. Cookies are included
// because the file URL is tied to the session that requested it; the bearer
// token is sent when one is available.
func downloadHeaders() map[string]string {
	headers := map[string]string{
		"User-Agent": UserAgent,
		"Referer":    siteBase + "/",
		"Origin":     siteBase,
	}
	for name, value := range configHeaders() {
		headers[name] = value
	}
	if jar, err := jarFn(); err == nil {
		headers["Cookie"] = cookieHeader(jar)
	}
	if token, err := currentAccessToken(); err == nil && token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	return headers
}

// DownloadFile streams one of the scene's download URLs with resume support.
func DownloadFile(ctx context.Context, fileURL, dest string, progress downloadfile.ProgressFunc) (int64, error) {
	fileURL = absoluteURL(fileURL)
	if fileURL == "" {
		return 0, fmt.Errorf("vrporn returned an empty download URL")
	}

	done, err := downloadfile.Download(ctx, fileURL, dest, downloadHeaders(), progress)
	if err != nil {
		return done, fmt.Errorf("downloading from vrporn: %w", err)
	}
	return done, nil
}
