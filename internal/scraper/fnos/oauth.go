package fnos

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"strings"
)

const DefaultOAuthClientID = "U1G8OGDF3Y"

type OAuthInfo struct {
	AuthorizeURL string `json:"authorize_url"`
	DesktopURL   string `json:"desktop_url"`
	ClientID     string `json:"client_id"`
	RedirectURI  string `json:"redirect_uri"`
	SameHostHint bool   `json:"same_host_hint"`
}

func splitHostname(rawHost string) string {
	h := strings.TrimSpace(rawHost)
	if h == "" {
		return ""
	}
	if strings.Contains(h, "://") {
		if u, err := url.Parse(h); err == nil {
			return u.Hostname()
		}
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		return strings.Trim(host, "[]")
	}
	return strings.Trim(h, "[]")
}

// OAuthURL constructs the official fnOS desktop OAuth redirect URL so the user
// can authorize trim.media in one click and share Trim-MC-token via the same host.
func (c *Client) OAuthURL(ctx context.Context, reqScheme, reqHost string) *OAuthInfo {
	local, _, _ := c.endpoints()

	appID := DefaultOAuthClientID
	remoteURL := ""
	if local.root != "" {
		if b, _, err := local.request(ctx, "/v/api/v1/sys/config", nil, nil, 1<<20); err == nil {
			var res struct {
				Code int `json:"code"`
				Data struct {
					NasOAuth struct {
						AppID string `json:"app_id"`
						URL   string `json:"url"`
					} `json:"nas_oauth"`
				} `json:"data"`
			}
			if json.Unmarshal(b, &res) == nil && res.Code == 0 {
				if id := strings.TrimSpace(res.Data.NasOAuth.AppID); id != "" {
					appID = id
				}
				remoteURL = strings.TrimRight(strings.TrimSpace(res.Data.NasOAuth.URL), "/")
			}
		}
	}

	reqHostOnly := splitHostname(reqHost)
	localHostOnly := splitHostname(local.root)
	scheme := "http"
	if strings.EqualFold(reqScheme, "https") {
		scheme = "https"
	}

	desktopOrigin := remoteURL
	if reqHostOnly != "" {
		if scheme == "https" && desktopOrigin != "" && strings.EqualFold(splitHostname(desktopOrigin), reqHostOnly) {
			// Keep configured HTTPS origin on same host.
		} else if scheme == "http" {
			desktopOrigin = "http://" + net.JoinHostPort(reqHostOnly, "5666")
		}
	}
	if desktopOrigin == "" && localHostOnly != "" {
		desktopOrigin = "http://" + net.JoinHostPort(localHostOnly, "5666")
	}
	if desktopOrigin == "" {
		desktopOrigin = "http://127.0.0.1:5666"
	}

	desktopHost := splitHostname(desktopOrigin)
	sameHost := reqHostOnly != "" && strings.EqualFold(reqHostOnly, desktopHost)

	redirectURI := desktopOrigin + "/v/oauth/result"
	q := url.Values{}
	q.Set("client_id", appID)
	q.Set("redirect_uri", redirectURI)
	q.Set("app_name", "飞牛影视")

	return &OAuthInfo{
		AuthorizeURL: desktopOrigin + "/signin?" + q.Encode(),
		DesktopURL:   desktopOrigin,
		ClientID:     appID,
		RedirectURI:  redirectURI,
		SameHostHint: sameHost,
	}
}

// ValidateCookie tests a candidate Trim-MC-token against local fnOS /v/api/v1/scrap/search.
func (c *Client) ValidateCookie(ctx context.Context, rawToken string) (string, error) {
	tok := NormalizeCookieToken(rawToken)
	if tok == "" {
		return "", errors.New("未检测到有效的 Trim-MC-token")
	}
	local, _, _ := c.endpoints()
	if local.root == "" {
		return "", errors.New("未配置飞牛影视服务地址，无法验证 Cookie")
	}
	probeGw := newGateway(local.root, false, tok, local.http)
	var rows []map[string]any
	err := probeGw.post(ctx, "/v/api/v1/scrap/search", map[string]any{
		"source": "tmdb_id", "source_keyword": "535167", "lan": "zh-CN",
	}, &rows)
	if err != nil {
		return "", err
	}
	return tok, nil
}
