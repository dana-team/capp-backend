package server

import (
	"bufio"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"golang.org/x/mod/semver"
)

type cliDownload struct {
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

func cliDownloads(version, baseURL string, logger *zap.Logger) gin.HandlerFunc {
	return cliDownloadsWithTransport(version, baseURL, nil, logger)
}

func cliDownloadsWithTransport(version, baseURL string, transport http.RoundTripper, logger *zap.Logger) gin.HandlerFunc {
	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" {
				return errors.New("CLI artifact redirect requires HTTPS")
			}
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			return nil
		},
	}
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		unavailable := func(stage string, fields ...zap.Field) {
			logger.Warn("CLI downloads unavailable", append([]zap.Field{zap.String("stage", stage)}, fields...)...)
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "CLI downloads unavailable"})
		}
		downloads := []cliDownload{}
		if baseURL == "" || !semver.IsValid(version) {
			c.JSON(http.StatusOK, gin.H{versionJSONKey: version, "downloads": downloads})
			return
		}
		base, err := url.Parse(baseURL)
		if err != nil || base.Scheme != "https" || base.Host == "" || base.RawQuery != "" || base.Fragment != "" || base.User != nil {
			unavailable("invalid artifact base URL")
			return
		}
		artifactURL := func(name string) string {
			return strings.TrimRight(base.String(), "/") + "/" + url.PathEscape(version) + "/" + name
		}
		req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, artifactURL("cappctl-sha256sums"), nil)
		if err != nil {
			unavailable("create checksum request", zap.Error(err))
			return
		}
		resp, err := client.Do(req)
		if err != nil {
			var urlErr *url.Error
			if errors.As(err, &urlErr) {
				err = urlErr.Err
			}
			unavailable("fetch checksums", zap.Error(err))
			return
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			unavailable("fetch checksums", zap.Int("status", resp.StatusCode))
			return
		}
		checksums := map[string]string{}
		scanner := bufio.NewScanner(io.LimitReader(resp.Body, 4096))
		for scanner.Scan() {
			fields := strings.Fields(scanner.Text())
			if len(fields) == 2 {
				checksums[strings.TrimPrefix(fields[1], "*")] = fields[0]
			}
		}
		if scanner.Err() != nil {
			unavailable("read checksums", zap.Error(scanner.Err()))
			return
		}
		for _, asset := range []struct{ os, name string }{
			{"linux", "cappctl-linux-amd64"},
			{"windows", "cappctl-windows-amd64.exe"},
		} {
			checksum := checksums[asset.name]
			digest, err := hex.DecodeString(checksum)
			if err != nil || len(digest) != 32 {
				unavailable("invalid or missing checksum", zap.String("asset", asset.name))
				return
			}
			link := artifactURL(asset.name)
			req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodHead, link, nil)
			if err != nil {
				unavailable("create asset request", zap.String("asset", asset.name), zap.Error(err))
				return
			}
			assetResp, err := client.Do(req)
			if err != nil {
				var urlErr *url.Error
				if errors.As(err, &urlErr) {
					err = urlErr.Err
				}
				unavailable("check asset", zap.String("asset", asset.name), zap.Error(err))
				return
			}
			_ = assetResp.Body.Close()
			if assetResp.StatusCode != http.StatusOK {
				unavailable("check asset", zap.String("asset", asset.name), zap.Int("status", assetResp.StatusCode))
				return
			}
			downloads = append(downloads, cliDownload{OS: asset.os, Arch: "amd64", URL: link, SHA256: checksum})
		}
		c.JSON(http.StatusOK, gin.H{versionJSONKey: version, "downloads": downloads})
	}
}
