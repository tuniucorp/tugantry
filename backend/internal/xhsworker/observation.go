package xhsworker

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image/jpeg"
	"net/http"
	"strings"
	"time"
)

// AuthObservation is a read-only, owner-bound login picture. Never log it.
type AuthObservation struct {
	SMSDispatch     *SMSDispatch           `json:"smsDispatch,omitempty"`
	AuthorizationID string                 `json:"authorizationId"`
	Available       bool                   `json:"available"`
	ReadOnly        bool                   `json:"readOnly"`
	Sequence        int64                  `json:"sequence,omitempty"`
	Width           int                    `json:"width,omitempty"`
	Height          int                    `json:"height,omitempty"`
	Image           string                 `json:"image,omitempty"`
	Components      *ObservationComponents `json:"components,omitempty"`
	Region          string                 `json:"region,omitempty"`
	ChallengeID     string                 `json:"challengeId,omitempty"`
	SMSChallenge    *SMSChallenge          `json:"smsChallenge,omitempty"`
	Submission      *SMSSubmission         `json:"submission,omitempty"`
}

type ObservationComponents struct {
	VisibleCaptchaRegions int `json:"visibleCaptchaRegions"`
	SMSCodeCandidates     int `json:"smsCodeCandidates"`
	VisibleInputFields    int `json:"visibleInputFields"`
	InitCaptchaFrames     int `json:"initCaptchaFrames"`
	InspectedFrames       int `json:"inspectedFrames"`
}

func (c *Client) AuthObservation(ctx context.Context, principal, authorizationID string) (AuthObservation, error) {
	var result AuthObservation
	if !ValidAttemptID(authorizationID) {
		return result, fmt.Errorf("invalid xiaohongshu authorization locator")
	}
	if !c.Enabled() {
		return result, fmt.Errorf("xiaohongshu observation unavailable")
	}
	client := *c
	httpClient := *c.http
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.http = &httpClient
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := client.post(ctx, "/v1/auth/observation", map[string]string{"principal": principal, "authorizationId": authorizationID}, &result); err != nil {
		return AuthObservation{}, err
	}
	if result.AuthorizationID != authorizationID || !result.ReadOnly {
		return AuthObservation{}, fmt.Errorf("invalid xiaohongshu observation")
	}
	if !result.Available {
		return AuthObservation{AuthorizationID: authorizationID, ReadOnly: true, SMSDispatch: result.SMSDispatch.Public()}, nil
	}
	result.SMSDispatch = result.SMSDispatch.Public()
	dimensions := result.Region == "" && result.Width == 1280 && result.Height == 960
	if result.Region == "sms" {
		dimensions = ValidAttemptID(result.ChallengeID) && result.Width >= 200 && result.Width <= 641 && result.Height >= 150 && result.Height <= 721
	}
	if result.SMSChallenge != nil && (result.Region != "sms" || result.SMSChallenge.ChallengeID != result.ChallengeID || !ValidAttemptID(result.SMSChallenge.ChallengeID)) {
		return AuthObservation{}, fmt.Errorf("invalid xiaohongshu observation")
	}
	if result.SMSChallenge != nil && (result.SMSDispatch == nil || result.SMSDispatch.State != "accepted") {
		result.SMSChallenge.Ready = false
	}
	if result.Submission != nil && !validSMSSubmission(*result.Submission) {
		return AuthObservation{}, fmt.Errorf("invalid xiaohongshu observation")
	}
	if result.Sequence < 1 || !dimensions || result.Components == nil || len(result.Image) > 192*1024 || !strings.HasPrefix(result.Image, "data:image/jpeg;base64,") {
		return AuthObservation{}, fmt.Errorf("invalid xiaohongshu observation")
	}
	for _, count := range []int{result.Components.VisibleCaptchaRegions, result.Components.SMSCodeCandidates, result.Components.VisibleInputFields, result.Components.InitCaptchaFrames, result.Components.InspectedFrames} {
		if count < 0 || count > 64 {
			return AuthObservation{}, fmt.Errorf("invalid xiaohongshu observation")
		}
	}
	data, err := base64.StdEncoding.Strict().DecodeString(strings.TrimPrefix(result.Image, "data:image/jpeg;base64,"))
	if err != nil {
		return AuthObservation{}, fmt.Errorf("invalid xiaohongshu observation")
	}
	image, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || image.Width != result.Width || image.Height != result.Height {
		return AuthObservation{}, fmt.Errorf("invalid xiaohongshu observation")
	}
	return result, nil
}
