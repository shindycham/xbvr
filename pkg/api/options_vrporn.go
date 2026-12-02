package api

import (
	"net/http"
	"strings"

	"github.com/emicklei/go-restful/v3"

	"github.com/xbapps/xbvr/pkg/config"
)

func (i ConfigResource) saveOptionsVRPornDownloader(req *restful.Request, resp *restful.Response) {
	var r RequestSaveOptionsVRPornDownloader
	if err := req.ReadEntity(&r); err != nil {
		log.Error(err)
		return
	}

	if r.ConcurrentDownloads < 1 {
		r.ConcurrentDownloads = 1
	}
	if strings.TrimSpace(r.CookieConfigKey) == "" {
		r.CookieConfigKey = "vrporn.com-downloader"
	}

	config.Config.VRPornDownloader.Enabled = r.Enabled
	config.Config.VRPornDownloader.DownloadDir = strings.TrimSpace(r.DownloadDir)
	config.Config.VRPornDownloader.CookieConfigKey = strings.TrimSpace(r.CookieConfigKey)
	config.Config.VRPornDownloader.UseFirefoxCookies = r.UseFirefoxCookies
	config.Config.VRPornDownloader.AutoRefreshToken = r.AutoRefreshToken
	config.Config.VRPornDownloader.RefreshToken = strings.TrimSpace(r.RefreshToken)
	config.Config.VRPornDownloader.ConcurrentDownloads = r.ConcurrentDownloads
	config.Config.VRPornDownloader.RescanAfterDownload = r.RescanAfterDownload
	config.SaveConfig()

	resp.WriteHeaderAndEntity(http.StatusOK, config.Config.VRPornDownloader)
}
