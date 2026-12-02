package blowvr

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/xbapps/xbvr/pkg/downloadfile"
)

// ErrNoScript reports that a scene has no toy script (HTTP 404). Callers can
// treat it as a normal outcome rather than a failed download.
var ErrNoScript = errors.New("the scene has no toy script")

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

// DownloadScript fetches a scene's toy script into dest. A missing script is
// reported as ErrNoScript instead of a failed transfer.
func DownloadScript(ctx context.Context, fileURL, dest string, progress downloadfile.ProgressFunc) (int64, error) {
	exists, err := scriptExists(ctx, fileURL)
	if err != nil {
		return 0, err
	}
	if !exists {
		return 0, ErrNoScript
	}
	return stream(ctx, fileURL, dest, progress, nil)
}

func scriptExists(ctx context.Context, fileURL string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, fileURL, nil)
	if err != nil {
		return false, err
	}
	headers, err := downloadHeaders()
	if err != nil {
		return false, err
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	default:
		return false, fmt.Errorf("blowvr answered HTTP %d for the toy script", resp.StatusCode)
	}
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
