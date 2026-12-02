package api

import (
	"net/http"
	"strings"

	"github.com/emicklei/go-restful/v3"

	"github.com/xbapps/xbvr/pkg/config"
)

func (i ConfigResource) saveOptionsBlowVRDownloader(req *restful.Request, resp *restful.Response) {
	var r RequestSaveOptionsBlowVRDownloader
	if err := req.ReadEntity(&r); err != nil {
		log.Error(err)
		return
	}

	if r.ConcurrentDownloads < 1 {
		r.ConcurrentDownloads = 1
	}
	if strings.TrimSpace(r.CookieConfigKey) == "" {
		r.CookieConfigKey = "blowvr.com-downloader"
	}

	config.Config.BlowVRDownloader.Enabled = r.Enabled
	config.Config.BlowVRDownloader.DownloadDir = strings.TrimSpace(r.DownloadDir)
	config.Config.BlowVRDownloader.CookieConfigKey = strings.TrimSpace(r.CookieConfigKey)
	config.Config.BlowVRDownloader.UseFirefoxCookies = r.UseFirefoxCookies
	config.Config.BlowVRDownloader.ConcurrentDownloads = r.ConcurrentDownloads
	config.Config.BlowVRDownloader.RescanAfterDownload = r.RescanAfterDownload
	config.Config.BlowVRDownloader.DownloadToyScripts = r.DownloadToyScripts
	config.SaveConfig()

	resp.WriteHeaderAndEntity(http.StatusOK, config.Config.BlowVRDownloader)
}
