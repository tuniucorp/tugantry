package dingtalkbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"tugantry/backend/internal/netguard"
	"strconv"
	"strings"
	"time"
)

const maxDownloadedImageBytes = 7 * 1024 * 1024

func (c *cardClient) downloadMessageImage(ctx context.Context, downloadCode string, index int) (Image, error) {
	token, err := c.accessToken(ctx)
	if err != nil {
		return Image{}, err
	}
	body, err := json.Marshal(map[string]string{"downloadCode": downloadCode, "robotCode": c.clientID})
	if err != nil {
		return Image{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, dingTalkAPIBase+"/v1.0/robot/messageFiles/download", bytes.NewReader(body))
	if err != nil {
		return Image{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-acs-dingtalk-access-token", token)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return Image{}, err
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if readErr != nil || resp.StatusCode/100 != 2 {
		return Image{}, fmt.Errorf("DingTalk message file API failed with HTTP %d", resp.StatusCode)
	}
	var result struct {
		DownloadURL string `json:"downloadUrl"`
	}
	if json.Unmarshal(raw, &result) != nil || !validDownloadURL(result.DownloadURL) {
		return Image{}, errors.New("invalid DingTalk message file response")
	}
	allowPrivateDownload := dingTalkAPIBase != "https://api.dingtalk.com" && strings.HasPrefix(result.DownloadURL, dingTalkAPIBase)
	downloadClient := &http.Client{
		Timeout:   30 * time.Second,
		Transport: netguard.NewTransport(allowPrivateDownload),
		CheckRedirect: func(req *http.Request, _ []*http.Request) error {
			if !validDownloadURL(req.URL.String()) {
				return errors.New("invalid DingTalk image redirect")
			}
			return nil
		},
	}
	downloadReq, err := http.NewRequestWithContext(ctx, http.MethodGet, result.DownloadURL, nil)
	if err != nil {
		return Image{}, err
	}
	downloadResp, err := downloadClient.Do(downloadReq)
	if err != nil {
		return Image{}, err
	}
	defer downloadResp.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(downloadResp.Body, maxDownloadedImageBytes+1))
	if readErr != nil || downloadResp.StatusCode/100 != 2 || len(data) == 0 || len(data) > maxDownloadedImageBytes {
		return Image{}, fmt.Errorf("DingTalk image download failed with HTTP %d", downloadResp.StatusCode)
	}
	return Image{Name: "dingtalk-image-" + strconv.Itoa(index), Data: data}, nil
}

func validDownloadURL(raw string) bool {
	target, err := url.Parse(raw)
	if err != nil || target.User != nil || target.Hostname() == "" || target.Fragment != "" {
		return false
	}
	if target.Scheme == "https" {
		return true
	}
	if target.Scheme != "http" {
		return false
	}
	base, err := url.Parse(dingTalkAPIBase)
	if err == nil && base.Scheme == "http" && strings.EqualFold(base.Host, target.Host) {
		return true
	}
	return trustedDingTalkAssetHost(target.Hostname())
}

func trustedDingTalkAssetHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, suffix := range []string{"dingtalk.com", "aliyuncs.com", "alicdn.com"} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}
