package xhsworker

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestXiaohongshuObservationValidatesOwnerLocatorAndActualJPEG(t *testing.T) {
	const locator = "00000000-0000-4000-8000-000000000001"
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 1280, 960)), &jpeg.Options{Quality: 45}); err != nil {
		t.Fatal(err)
	}
	picture := AuthObservation{AuthorizationID: locator, Available: true, ReadOnly: true, Sequence: 1, Width: 1280, Height: 960, Image: "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(encoded.Bytes()), Components: &ObservationComponents{InspectedFrames: 1}}
	for _, scenario := range []string{"valid", "foreign-locator", "oversized", "not-jpeg", "not-readonly", "bad-count", "inactive"} {
		t.Run(scenario, func(t *testing.T) {
			value := picture
			counts := *picture.Components
			value.Components = &counts
			switch scenario {
			case "foreign-locator":
				value.AuthorizationID = "00000000-0000-4000-8000-000000000002"
			case "oversized":
				value.Image = strings.Repeat("x", 192*1024+1)
			case "not-jpeg":
				value.Image = "data:image/jpeg;base64,YWJjZA=="
			case "not-readonly":
				value.ReadOnly = false
			case "bad-count":
				value.Components.SMSCodeCandidates = 65
			case "inactive":
				value.Available = false
			}
			var calls atomic.Int32
			worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var input map[string]string
				if json.NewDecoder(r.Body).Decode(&input) != nil || len(input) != 2 || input["principal"] != "employee-a" || input["authorizationId"] != locator || r.URL.Path != "/v1/auth/observation" {
					t.Error("incorrect observation identity contract")
				}
				_ = json.NewEncoder(w).Encode(value)
			}))
			defer worker.Close()
			client := NewClient(worker.URL, "01234567890123456789012345678901", time.Second)
			if _, err := client.AuthObservation(context.Background(), "employee-a", "invalid"); err == nil || calls.Load() != 0 {
				t.Fatal("invalid locator reached worker")
			}
			result, err := client.AuthObservation(context.Background(), "employee-a", locator)
			if scenario == "valid" {
				if err != nil || !result.Available {
					t.Fatal("valid observation rejected", err)
				}
			} else if scenario == "inactive" {
				if err != nil || result.Image != "" || result.Components != nil {
					t.Fatal("inactive observation retained a picture")
				}
			} else if err == nil {
				t.Fatal("invalid observation accepted")
			}
		})
	}
}

func TestXiaohongshuObservationDoesNotFollowRedirects(t *testing.T) {
	var forwarded atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { forwarded.Store(true); w.WriteHeader(http.StatusOK) }))
	defer target.Close()
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer worker.Close()
	client := NewClient(worker.URL, "01234567890123456789012345678901", time.Second)
	if _, err := client.AuthObservation(context.Background(), "employee-a", "00000000-0000-4000-8000-000000000001"); err == nil || forwarded.Load() {
		t.Fatal("observation redirect was not rejected")
	}
}

func TestXiaohongshuSMSObservationBindsCroppedJPEGAndChallenge(t *testing.T) {
	const locator = "00000000-0000-4000-8000-000000000001"
	const challenge = "00000000-0000-4000-8000-000000000002"
	var jpegData bytes.Buffer
	if err := jpeg.Encode(&jpegData, image.NewRGBA(image.Rect(0, 0, 400, 400)), nil); err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"valid", "foreign-challenge", "wrong-region", "wrong-dimensions", "false-success", "inactive"} {
		t.Run(scenario, func(t *testing.T) {
			value := AuthObservation{SMSDispatch: &SMSDispatch{State: "accepted", Phase: "send"}, AuthorizationID: locator, Available: true, ReadOnly: true, Sequence: 1, Region: "sms", ChallengeID: challenge, Width: 400, Height: 400, Image: "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpegData.Bytes()), Components: &ObservationComponents{SMSCodeCandidates: 1}, SMSChallenge: &SMSChallenge{ChallengeID: challenge, Ready: true}}
			switch scenario {
			case "foreign-challenge":
				value.SMSChallenge.ChallengeID = locator
			case "wrong-region":
				value.Region = ""
			case "wrong-dimensions":
				value.Width = 401
			case "false-success":
				value.Submission = &SMSSubmission{ChallengeID: challenge, SubmissionID: locator, State: "authorized"}
			case "inactive":
				value.Available = false
			}
			worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _ = json.NewEncoder(w).Encode(value) }))
			defer worker.Close()
			client := NewClient(worker.URL, "01234567890123456789012345678901", time.Second)
			result, err := client.AuthObservation(context.Background(), "owner", locator)
			if scenario == "valid" {
				if err != nil || result.SMSChallenge == nil || !result.SMSChallenge.Ready {
					t.Fatal("valid cropped SMS picture rejected")
				}
			} else if scenario == "inactive" {
				if err != nil || result.SMSChallenge != nil || result.Image != "" || result.Submission != nil {
					t.Fatal("inactive SMS picture retained private state")
				}
			} else if err == nil {
				t.Fatal("unbound SMS picture accepted")
			}
		})
	}
}
