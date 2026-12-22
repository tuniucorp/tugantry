package dingtalkbot

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/singleflight"
)

const cardMaxContent = 16000

var dingTalkAPIBase = "https://api.dingtalk.com"

type cardPublisher interface {
	Create(context.Context, cardTarget) (cardSession, error)
}

type cardTarget struct {
	ConversationType string
	ConversationID   string
	SenderStaffID    string
}

type cardSession interface {
	Update(context.Context, string, int, bool) error
}

type cardClient struct {
	clientID, clientSecret, templateID string
	httpClient                         *http.Client
	mu                                 sync.RWMutex
	token                              string
	tokenExpires                       time.Time
	tokenGroup                         singleflight.Group
}

type platformCard struct {
	client     *cardClient
	outTrackID string
	lastUpdate time.Time
	inputting  bool
}

func newCardClient(clientID, clientSecret, templateID string) *cardClient {
	return &cardClient{
		clientID: clientID, clientSecret: clientSecret, templateID: strings.TrimSpace(templateID),
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}
}

func (c *cardClient) Create(ctx context.Context, target cardTarget) (cardSession, error) {
	createSpaceModel := map[string]any{}
	deliverSpaceModel := map[string]any{}
	openSpaceID := ""
	switch target.ConversationType {
	case "1":
		if !validStaffID(target.SenderStaffID) {
			return nil, errors.New("invalid DingTalk staff ID")
		}
		openSpaceID = "dtv1.card//IM_ROBOT." + target.SenderStaffID
		createSpaceModel["imRobotOpenSpaceModel"] = map[string]any{"supportForward": true}
		deliverSpaceModel["imRobotOpenDeliverModel"] = map[string]string{
			"robotCode": c.clientID,
			"spaceType": "IM_ROBOT",
		}
	case "2":
		if !validConversationID(target.ConversationID) {
			return nil, errors.New("invalid DingTalk conversation ID")
		}
		openSpaceID = "dtv1.card//IM_GROUP." + target.ConversationID
		createSpaceModel["imGroupOpenSpaceModel"] = map[string]any{"supportForward": true}
		deliverSpaceModel["imGroupOpenDeliverModel"] = map[string]string{
			"robotCode": c.clientID,
		}
	default:
		return nil, errors.New("invalid DingTalk conversation type")
	}
	outTrackID, err := randomCardID()
	if err != nil {
		return nil, err
	}
	createPayload := map[string]any{
		"cardTemplateId": c.templateID,
		"outTrackId":     outTrackID,
		"cardData": map[string]any{"cardParamMap": map[string]string{
			"config": `{"autoLayout":true}`,
		}},
		"callbackType": "STREAM",
	}
	for key, value := range createSpaceModel {
		createPayload[key] = value
	}
	if err = c.call(ctx, http.MethodPost, "/v1.0/card/instances", createPayload); err != nil {
		return nil, err
	}
	deliverPayload := map[string]any{
		"outTrackId":  outTrackID,
		"userIdType":  1,
		"openSpaceId": openSpaceID,
	}
	for key, value := range deliverSpaceModel {
		deliverPayload[key] = value
	}
	if err = c.call(ctx, http.MethodPost, "/v1.0/card/instances/deliver", deliverPayload); err != nil {
		return nil, err
	}
	return &platformCard{client: c, outTrackID: outTrackID}, nil
}

func (c *platformCard) Update(ctx context.Context, content string, status int, final bool) error {
	if status < StatusProcessing || status > StatusFailed {
		return errors.New("invalid DingTalk card status")
	}
	content = cardContent(content)
	if status == StatusInputting {
		if !c.inputting {
			if err := c.setContent(ctx, content, status); err != nil {
				return err
			}
			c.inputting = true
			c.lastUpdate = time.Now()
		}
		if !final && time.Since(c.lastUpdate) < 800*time.Millisecond {
			return nil
		}
		if err := c.client.call(ctx, http.MethodPut, "/v1.0/card/streaming", map[string]any{
			"outTrackId": c.outTrackID,
			"guid":       mustRandomCardID(),
			"key":        "msgContent",
			"content":    content,
			"isFull":     true,
			"isFinalize": final,
			"isError":    false,
		}); err != nil {
			return err
		}
		c.lastUpdate = time.Now()
		if !final {
			return nil
		}
	}
	if final && status == StatusFinished {
		if !c.inputting {
			if err := c.setContent(ctx, content, StatusInputting); err != nil {
				return err
			}
			c.inputting = true
		}
		if err := c.client.call(ctx, http.MethodPut, "/v1.0/card/streaming", map[string]any{
			"outTrackId": c.outTrackID, "guid": mustRandomCardID(), "key": "msgContent",
			"content": content, "isFull": true, "isFinalize": true, "isError": false,
		}); err != nil {
			return err
		}
	}
	return c.setContent(ctx, content, status)
}

func (c *platformCard) setContent(ctx context.Context, content string, status int) error {
	return c.client.call(ctx, http.MethodPut, "/v1.0/card/instances", map[string]any{
		"outTrackId": c.outTrackID,
		"cardUpdateOptions": map[string]bool{
			"updateCardDataByKey": true,
		},
		"cardData": map[string]any{"cardParamMap": map[string]string{
			"flowStatus":        fmt.Sprint(status),
			"msgContent":        content,
			"staticMsgContent":  "",
			"sys_full_json_obj": `{"order":["msgContent"]}`,
			"config":            `{"autoLayout":true}`,
		}},
	})
}

func (c *cardClient) accessToken(ctx context.Context) (string, error) {
	c.mu.RLock()
	if c.token != "" && time.Now().Before(c.tokenExpires.Add(-5*time.Minute)) {
		token := c.token
		c.mu.RUnlock()
		return token, nil
	}
	c.mu.RUnlock()

	ch := c.tokenGroup.DoChan("accessToken", func() (any, error) {
		c.mu.RLock()
		if c.token != "" && time.Now().Before(c.tokenExpires.Add(-5*time.Minute)) {
			token := c.token
			c.mu.RUnlock()
			return token, nil
		}
		c.mu.RUnlock()

		reqCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		body, _ := json.Marshal(map[string]string{"appKey": c.clientID, "appSecret": c.clientSecret})
		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, dingTalkAPIBase+"/v1.0/oauth2/accessToken", bytes.NewReader(body))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil || resp.StatusCode/100 != 2 {
			return "", fmt.Errorf("DingTalk access token request failed with HTTP %d", resp.StatusCode)
		}
		var result struct {
			AccessToken string `json:"accessToken"`
			ExpireIn    int64  `json:"expireIn"`
		}
		if json.Unmarshal(raw, &result) != nil || result.AccessToken == "" {
			return "", errors.New("invalid DingTalk access token response")
		}
		if result.ExpireIn <= 0 {
			result.ExpireIn = 7200
		}
		c.mu.Lock()
		c.token, c.tokenExpires = result.AccessToken, time.Now().Add(time.Duration(result.ExpireIn)*time.Second)
		c.mu.Unlock()
		return result.AccessToken, nil
	})
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return "", res.Err
		}
		return res.Val.(string), nil
	}
}

func (c *cardClient) call(ctx context.Context, method, path string, payload map[string]any) error {
	token, err := c.accessToken(ctx)
	if err != nil {
		return err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, dingTalkAPIBase+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-acs-dingtalk-access-token", token)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if readErr != nil || resp.StatusCode/100 != 2 {
		return fmt.Errorf("DingTalk card API %s failed with HTTP %d", path, resp.StatusCode)
	}
	var result map[string]any
	if len(raw) > 0 && json.Unmarshal(raw, &result) == nil {
		if success, ok := result["success"].(bool); ok && !success {
			return fmt.Errorf("DingTalk card API %s reported failure", path)
		}
		if deliveries, ok := result["result"].([]any); ok {
			for _, delivery := range deliveries {
				if item, ok := delivery.(map[string]any); ok {
					if success, exists := item["success"].(bool); exists && !success {
						return fmt.Errorf("DingTalk card delivery reported failure")
					}
				}
			}
		}
	}
	return nil
}

func randomCardID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "tugantry_" + hex.EncodeToString(raw[:]), nil
}

func mustRandomCardID() string {
	value, err := randomCardID()
	if err != nil {
		return fmt.Sprintf("tugantry_%d", time.Now().UnixNano())
	}
	return value
}

func validConversationID(value string) bool {
	if len(value) < 8 || len(value) > 256 {
		return false
	}
	for _, r := range value {
		if !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/=_-", r) {
			return false
		}
	}
	return true
}

func validStaffID(value string) bool {
	if len(value) < 1 || len(value) > 256 {
		return false
	}
	for _, r := range value {
		if !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/=_-", r) {
			return false
		}
	}
	return true
}

func cardContent(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		value = "任务已完成。"
	}
	value = "### TuGantry\n\n" + value
	if len(value) <= cardMaxContent {
		return value
	}
	suffix := "\n\n[内容过长，已截断]"
	cut := cardMaxContent - len(suffix)
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut] + suffix
}
