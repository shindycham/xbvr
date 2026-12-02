package vrporn

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/xbapps/xbvr/pkg/config"
)

// User access tokens on vrporn.com are short-lived JWTs; the refresh token
// cookie is the long-lived one. When automatic refresh is enabled xbvr
// exchanges the refresh token for a new pair on demand, and persists the
// rotated refresh token: the old one stops working after a refresh, so losing
// the new one breaks the chain until it is replaced by hand.
const refreshSafetyWindow = 2 * time.Minute

var tokenCache struct {
	mu     sync.Mutex
	atoken string
	expiry time.Time
}

// refreshMu serialises refreshing. The site rotates the refresh token on every
// use, so two refreshes at once would each invalidate the other's token.
var refreshMu sync.Mutex

// saveConfig is overridable in tests so they do not write to the live database.
var saveConfig = config.SaveConfig

func setCachedToken(token string, expiry time.Time) {
	tokenCache.mu.Lock()
	tokenCache.atoken = token
	tokenCache.expiry = expiry
	tokenCache.mu.Unlock()
}

func clearCachedToken() {
	tokenCache.mu.Lock()
	tokenCache.atoken = ""
	tokenCache.expiry = time.Time{}
	tokenCache.mu.Unlock()
}

type tokenClaims struct {
	Exp int64 `json:"exp"`
	// Usc is the account status code: 1 inactive, 100 active, 200 canceled,
	// 300 expired. The site itself uses it to decide whether paid downloads
	// are allowed.
	Usc  int `json:"usc"`
	User struct {
		Usc int `json:"usc"`
	} `json:"user"`
}

func decodeClaims(token string) (tokenClaims, bool) {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return tokenClaims{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		payload, err = base64.URLEncoding.DecodeString(parts[1])
		if err != nil {
			return tokenClaims{}, false
		}
	}
	var claims tokenClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return tokenClaims{}, false
	}
	return claims, true
}

func jwtExpiry(token string) (time.Time, bool) {
	claims, ok := decodeClaims(token)
	if !ok || claims.Exp == 0 {
		return time.Time{}, false
	}
	return time.Unix(claims.Exp, 0), true
}

func tokenValid(token string) bool {
	if token == "" {
		return false
	}
	exp, ok := jwtExpiry(token)
	if !ok {
		return true // opaque token; the server will reject it if it is bad
	}
	return time.Until(exp) > refreshSafetyWindow
}

// subscriptionExpired reports whether the access token says the account may no
// longer download full videos. An opaque or claim-less token is left to the
// server to judge.
func subscriptionExpired(token string) bool {
	if token == "" {
		return false
	}
	claims, ok := decodeClaims(token)
	if !ok {
		return false
	}
	status := claims.Usc
	if status == 0 {
		status = claims.User.Usc
	}
	switch status {
	case 0:
		// No status claim: leave the decision to the API.
		return false
	case 100, 200: // active, canceled but still inside the billing period
		return false
	default: // inactive, expired or unknown
		return true
	}
}

// currentAccessToken returns a usable bearer token, refreshing it when
// automatic refresh is enabled. An empty token means the request should go out
// anonymously; the content API still answers with public (trailer) sources.
func currentAccessToken() (string, error) {
	tokenCache.mu.Lock()
	if tokenCache.atoken != "" && time.Until(tokenCache.expiry) > refreshSafetyWindow {
		token := tokenCache.atoken
		tokenCache.mu.Unlock()
		return token, nil
	}
	tokenCache.mu.Unlock()

	jar, _ := jarFn()
	jarToken := jar["atoken"]
	if tokenValid(jarToken) {
		if exp, ok := jwtExpiry(jarToken); ok {
			setCachedToken(jarToken, exp)
		} else {
			setCachedToken(jarToken, time.Now().Add(10*time.Minute))
		}
		return jarToken, nil
	}

	if !config.Config.VRPornDownloader.AutoRefreshToken {
		return "", nil
	}

	refreshMu.Lock()
	defer refreshMu.Unlock()

	// Another caller may have refreshed while this one waited.
	tokenCache.mu.Lock()
	if tokenCache.atoken != "" && time.Until(tokenCache.expiry) > refreshSafetyWindow {
		token := tokenCache.atoken
		tokenCache.mu.Unlock()
		return token, nil
	}
	tokenCache.mu.Unlock()

	return refreshFromStoredToken()
}

// forceRefreshToken throws away the cached access token and refreshes from the
// stored refresh token. This covers the case the expiry check cannot detect:
// the API rejects a token xbvr still believed usable.
func forceRefreshToken() (string, error) {
	refreshMu.Lock()
	defer refreshMu.Unlock()

	clearCachedToken()
	return refreshFromStoredToken()
}

// refreshFromStoredToken exchanges the stored refresh token for a new pair and
// persists the rotated one. refreshMu must be held.
func refreshFromStoredToken() (string, error) {
	jar, _ := jarFn()

	rtoken := strings.TrimSpace(config.Config.VRPornDownloader.RefreshToken)
	if rtoken == "" {
		rtoken = jar["rtoken"]
	}
	if rtoken == "" {
		return "", fmt.Errorf("vrporn automatic refresh is enabled but no refresh token is available (log in to vrporn.com or set one in Options -> VRPorn Downloader)")
	}

	atoken, newRtoken, err := refreshAccessToken(rtoken)
	if err != nil {
		return "", err
	}

	if exp, ok := jwtExpiry(atoken); ok {
		setCachedToken(atoken, exp)
	} else {
		setCachedToken(atoken, time.Now().Add(10*time.Minute))
	}

	// The rotated token must be persisted: the old one stops working after
	// this refresh, so losing the new one breaks the chain.
	if newRtoken != "" && newRtoken != config.Config.VRPornDownloader.RefreshToken {
		config.Config.VRPornDownloader.RefreshToken = newRtoken
		saveConfig()
	}
	return atoken, nil
}

// refreshAccessToken exchanges a refresh token for a new token pair.
func refreshAccessToken(rtoken string) (string, string, error) {
	endpoint := userAPIBase + "/v1/auth/refresh-token?refresh_token=" + url.QueryEscape(rtoken)

	req, err := http.NewRequest(http.MethodPost, endpoint, nil)
	if err != nil {
		return "", "", err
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

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("vrporn token refresh failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == 465 {
		return "", "", fmt.Errorf("vrporn refresh token was rejected (expired or revoked). Log in to vrporn.com again and update the cookies or refresh token")
	}
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("vrporn token refresh returned HTTP %d", resp.StatusCode)
	}

	var parsed struct {
		Data struct {
			Token struct {
				Atoken string `json:"atoken"`
				Rtoken string `json:"rtoken"`
			} `json:"token"`
		} `json:"data"`
		Token struct {
			Atoken string `json:"atoken"`
			Rtoken string `json:"rtoken"`
		} `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return "", "", fmt.Errorf("vrporn token refresh returned an unexpected response: %w", err)
	}

	atoken := parsed.Data.Token.Atoken
	rtokenOut := parsed.Data.Token.Rtoken
	if atoken == "" {
		atoken = parsed.Token.Atoken
		rtokenOut = parsed.Token.Rtoken
	}
	if atoken == "" {
		return "", "", fmt.Errorf("vrporn token refresh did not return an access token")
	}
	return atoken, rtokenOut, nil
}

// TokenStatus reports the current access token state for the options UI.
func TokenStatus() (expiry time.Time, valid bool, autoRefresh bool, hasRefreshToken bool) {
	if jar, err := jarFn(); err == nil {
		if jarToken := jar["atoken"]; jarToken != "" {
			if exp, ok := jwtExpiry(jarToken); ok {
				expiry = exp
				valid = time.Now().Before(exp)
			} else {
				valid = true
			}
		}
	}

	tokenCache.mu.Lock()
	if tokenCache.atoken != "" && tokenCache.expiry.After(expiry) {
		expiry = tokenCache.expiry
		valid = time.Now().Before(expiry)
	}
	tokenCache.mu.Unlock()

	return expiry, valid,
		config.Config.VRPornDownloader.AutoRefreshToken,
		strings.TrimSpace(config.Config.VRPornDownloader.RefreshToken) != ""
}
