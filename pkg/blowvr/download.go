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
//
// A refused authorisation is not fatal: trial accounts and exhausted daily
// limits are rejected there, but the signed file URL from the page still
// serves the transfer. The site's reason is only reported if the transfer
// fails as well.
func DownloadFile(ctx context.Context, fileURL, dest string, progress downloadfile.ProgressFunc) (int64, error) {
	authErr := authorizeDownload(fileURL)
	return stream(ctx, fileURL, dest, progress, authErr)
}

// DownloadFileDirect streams a file URL the user copied out of the browser's
// developer console. The account check is skipped entirely.
func DownloadFileDirect(ctx context.Context, fileURL, dest string, progress downloadfile.ProgressFunc) (int64, error) {
	return stream(ctx, fileURL, dest, progress, nil)
}

func stream(ctx context.Context, fileURL, dest string, progress downloadfile.ProgressFunc, authErr error) (int64, error) {
	headers, err := downloadHeaders()
	if err != nil {
		return 0, err
	}
	done, err := downloadfile.Download(ctx, fileURL, dest, headers, progress)
	if err != nil {
		if authErr != nil {
			return done, fmt.Errorf("downloading from blowvr: %w (site said: %v)", err, authErr)
		}
		return done, fmt.Errorf("downloading from blowvr: %w", err)
	}
	return done, nil
}
