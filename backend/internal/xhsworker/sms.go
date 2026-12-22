package xhsworker

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"time"
)

type SMSChallenge struct {
	ChallengeID string `json:"challengeId"`
	Ready       bool   `json:"ready"`
	Submitted   bool   `json:"submitted"`
	Retry       bool   `json:"retry"`
}

type SMSSubmissionRequest struct {
	AuthorizationID string `json:"authorizationId"`
	ChallengeID     string `json:"challengeId"`
	SubmissionID    string `json:"submissionId"`
	Code            string `json:"code"`
}

type SMSSubmission struct {
	AuthorizationID string `json:"authorizationId,omitempty"`
	ChallengeID     string `json:"challengeId"`
	SubmissionID    string `json:"submissionId"`
	State           string `json:"state"`
}

var smsCodePattern = regexp.MustCompile(`^[0-9]{6}$`)

func ValidSMSRequest(value SMSSubmissionRequest) bool {
	return ValidAttemptID(value.AuthorizationID) && ValidAttemptID(value.ChallengeID) && ValidAttemptID(value.SubmissionID) && smsCodePattern.MatchString(value.Code)
}

func validSMSSubmission(value SMSSubmission) bool {
	if !ValidAttemptID(value.ChallengeID) || !ValidAttemptID(value.SubmissionID) {
		return false
	}
	switch value.State {
	case "pending", "delivered", "rejected", "unknown", "interrupted":
		return true
	}
	return false
}

// SubmitSMS only delivers a person's input. Its receipt never proves login success.
func (c *Client) SubmitSMS(ctx context.Context, principal string, input SMSSubmissionRequest) (SMSSubmission, error) {
	if !c.Enabled() || !ValidSMSRequest(input) {
		return SMSSubmission{}, fmt.Errorf("xiaohongshu verification unavailable")
	}
	client, transport := *c, *c.http
	transport.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.http = &transport
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var result SMSSubmission
	err := client.post(ctx, "/v1/auth/sms", map[string]string{"principal": principal, "authorizationId": input.AuthorizationID, "challengeId": input.ChallengeID, "submissionId": input.SubmissionID, "code": input.Code}, &result)
	input.Code = ""
	if err != nil {
		return SMSSubmission{}, err
	}
	if !validSMSSubmission(result) || result.AuthorizationID != input.AuthorizationID || result.ChallengeID != input.ChallengeID || result.SubmissionID != input.SubmissionID {
		return SMSSubmission{}, fmt.Errorf("invalid xiaohongshu verification receipt")
	}
	return result, nil
}
