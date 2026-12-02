package blowvr

import (
	"context"
	"fmt"

	"github.com/xbapps/xbvr/pkg/downloadfile"
)

// downloadHeaders builds the headers the CDN expects. Cookies are included
// because the signed file URL is tied to the session that requested it.
func downloadHeaders() (map[string]string, error) {
	headers := map[string]string{
		"User-Agent": UserAgent,
		"Referer":    siteBase + "/",
		"Origin":     siteBase,
	}
	for name, value := range configHeaders() {
		headers[name] = value
	}
	jar, err := jarFn()
	if err != nil {
		return headers, err
	}
	headers["Cookie"] = cookieHeader(jar)
	return headers, nil
}

// DownloadFile authorises the download with the site's own account endpoint,
// then streams the file with resume support.
func DownloadFile(ctx context.Context, fileURL, dest string, progress downloadfile.ProgressFunc) (int64, error) {
	if err := authorizeDownload(fileURL); err != nil {
		return 0, err
	}
	headers, err := downloadHeaders()
	if err != nil {
		return 0, err
	}
	done, err := downloadfile.Download(ctx, fileURL, dest, headers, progress)
	if err != nil {
		return done, fmt.Errorf("downloading from blowvr: %w", err)
	}
	return done, nil
}
