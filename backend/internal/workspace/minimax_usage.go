package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"tugantry/backend/internal/minimaxpricing"
)

const miniMaxUsageDays = 30

type MiniMaxUsageMetrics struct {
	Requests                 int   `json:"requests"`
	ImageRequests            int   `json:"imageRequests"`
	RequestedImages          int   `json:"requestedImages"`
	SuccessfulImages         int   `json:"successfulImages"`
	VideoRequests            int   `json:"videoRequests"`
	VideoSeconds             int   `json:"videoSeconds"`
	Video2KSeconds           int   `json:"video2KSeconds"`
	Video768Seconds          int   `json:"video768Seconds"`
	UsageReportedVideos      int   `json:"usageReportedVideos"`
	ActualInputVideoSeconds  int   `json:"actualInputVideoSeconds"`
	ActualOutputVideoSeconds int   `json:"actualOutputVideoSeconds"`
	InputImages              int   `json:"inputImages"`
	TotalTokens              int64 `json:"totalTokens"`
	PromptTokens             int64 `json:"promptTokens"`
	CompletionTokens         int64 `json:"completionTokens"`
	PricedRequests           int   `json:"pricedRequests"`
	BackfilledPricedRequests int   `json:"backfilledPricedRequests"`
	EstimatedCostMilliCNY    int64 `json:"estimatedCostMilliCNY"`
	Succeeded                int   `json:"succeeded"`
	InProgress               int   `json:"inProgress"`
	Failed                   int   `json:"failed"`
	Unknown                  int   `json:"unknown"`
}

type MiniMaxDailyUsage struct {
	Date string `json:"date"`
	MiniMaxUsageMetrics
}

type MiniMaxUsage struct {
	Available      bool                `json:"available"`
	PeriodStart    string              `json:"periodStart,omitempty"`
	PeriodEnd      string              `json:"periodEnd,omitempty"`
	PricingVersion string              `json:"pricingVersion,omitempty"`
	Total          MiniMaxUsageMetrics `json:"total"`
	Daily          []MiniMaxDailyUsage `json:"daily"`
}

// MiniMaxUsage returns employee-scoped, auditable generation usage. It derives
// only quantities and states from operation records; prompts and provider
// credentials never leave the Store through this projection.
func (s *Store) MiniMaxUsage(ctx context.Context, owner string) (MiniMaxUsage, error) {
	owner = strings.TrimSpace(owner)
	if owner == "" {
		return MiniMaxUsage{}, errors.New("owner is required")
	}
	location := time.FixedZone("Asia/Shanghai", 8*60*60)
	now := time.Now().In(location)
	end := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, location)
	start := end.AddDate(0, 0, -(miniMaxUsageDays - 1))
	usage := MiniMaxUsage{
		Available:      true,
		PeriodStart:    start.Format("2006-01-02"),
		PeriodEnd:      end.Format("2006-01-02"),
		PricingVersion: minimaxpricing.Version,
		Daily:          make([]MiniMaxDailyUsage, 0, miniMaxUsageDays),
	}
	daily := make(map[string]int, miniMaxUsageDays)
	for day := start; !day.After(end); day = day.AddDate(0, 0, 1) {
		item := MiniMaxDailyUsage{Date: day.Format("2006-01-02")}
		usage.Daily = append(usage.Daily, item)
		daily[item.Date] = len(usage.Daily) - 1
	}

	rows, err := s.db.QueryContext(ctx, `SELECT operation,status,payload_json,result_json,created_at FROM integration_operations WHERE owner=? AND provider='minimax' AND operation IN ('image.generate','video.generate') AND created_at>=? AND created_at<? ORDER BY created_at`, owner, start.UTC().Format(time.RFC3339Nano), end.AddDate(0, 0, 1).UTC().Format(time.RFC3339Nano))
	if err != nil {
		return MiniMaxUsage{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var operation, status, payloadJSON, resultJSON, createdAt string
		if err = rows.Scan(&operation, &status, &payloadJSON, &resultJSON, &createdAt); err != nil {
			return MiniMaxUsage{}, err
		}
		// Pending/rejected confirmations never reached the paid provider call.
		if status == "pending" || status == "aborted" {
			continue
		}
		created, parseErr := time.Parse(time.RFC3339Nano, createdAt)
		if parseErr != nil {
			continue
		}
		index, found := daily[created.In(location).Format("2006-01-02")]
		if !found {
			continue
		}
		accumulateMiniMaxUsage(&usage.Total, operation, status, payloadJSON, resultJSON)
		accumulateMiniMaxUsage(&usage.Daily[index].MiniMaxUsageMetrics, operation, status, payloadJSON, resultJSON)
	}
	if err = rows.Err(); err != nil {
		return MiniMaxUsage{}, err
	}
	return usage, nil
}

func accumulateMiniMaxUsage(metrics *MiniMaxUsageMetrics, operation, status, payloadJSON, resultJSON string) {
	metrics.Requests++
	switch status {
	case "success":
		metrics.Succeeded++
	case "executing", "accepted", "building":
		metrics.InProgress++
	case "failed":
		metrics.Failed++
	default:
		metrics.Unknown++
	}
	switch operation {
	case "image.generate":
		metrics.ImageRequests++
		var payload struct {
			Count int `json:"count"`
		}
		if json.Unmarshal([]byte(payloadJSON), &payload) == nil && payload.Count > 0 {
			metrics.RequestedImages += payload.Count
		}
		var result struct {
			ImageCount int `json:"imageCount"`
		}
		if status == "success" && json.Unmarshal([]byte(resultJSON), &result) == nil && result.ImageCount > 0 {
			metrics.SuccessfulImages += result.ImageCount
		}
	case "video.generate":
		metrics.VideoRequests++
		var payload struct {
			Duration   int    `json:"duration"`
			Resolution string `json:"resolution"`
		}
		if json.Unmarshal([]byte(payloadJSON), &payload) != nil || payload.Duration <= 0 {
			return
		}
		metrics.VideoSeconds += payload.Duration
		switch strings.ToUpper(payload.Resolution) {
		case "2K":
			metrics.Video2KSeconds += payload.Duration
		case "768P":
			metrics.Video768Seconds += payload.Duration
		}
	}
	var result struct {
		Usage struct {
			InputSeconds     int   `json:"inputSeconds"`
			OutputSeconds    int   `json:"outputSeconds"`
			InputImageCount  int   `json:"inputImageCount"`
			TotalTokens      int64 `json:"totalTokens"`
			PromptTokens     int64 `json:"promptTokens"`
			CompletionTokens int64 `json:"completionTokens"`
		} `json:"usage"`
		BillingEstimate struct {
			Version     string `json:"version"`
			Currency    string `json:"currency"`
			AmountMilli int64  `json:"amountMilli"`
		} `json:"billingEstimate"`
	}
	if json.Unmarshal([]byte(resultJSON), &result) != nil {
		return
	}
	if operation == "video.generate" && status == "success" && result.Usage.OutputSeconds > 0 {
		metrics.UsageReportedVideos++
		metrics.ActualInputVideoSeconds += result.Usage.InputSeconds
		metrics.ActualOutputVideoSeconds += result.Usage.OutputSeconds
		metrics.InputImages += result.Usage.InputImageCount
		metrics.TotalTokens += result.Usage.TotalTokens
		metrics.PromptTokens += result.Usage.PromptTokens
		metrics.CompletionTokens += result.Usage.CompletionTokens
	}
	if result.BillingEstimate.Version == minimaxpricing.Version && result.BillingEstimate.Currency == "CNY" && result.BillingEstimate.AmountMilli >= 0 {
		metrics.PricedRequests++
		metrics.EstimatedCostMilliCNY += result.BillingEstimate.AmountMilli
		return
	}
	if status != "success" {
		return
	}
	var amount int64
	var priced bool
	switch operation {
	case "image.generate":
		var imageResult struct {
			ImageCount int64 `json:"imageCount"`
		}
		if json.Unmarshal([]byte(resultJSON), &imageResult) == nil {
			amount, priced = minimaxpricing.ImageMilliCNY(imageResult.ImageCount)
		}
	case "video.generate":
		if result.Usage.OutputSeconds > 0 {
			var videoResult struct {
				Resolution string `json:"resolution"`
			}
			if json.Unmarshal([]byte(resultJSON), &videoResult) == nil {
				amount, priced = minimaxpricing.H3GenerationMilliCNY(videoResult.Resolution, int64(result.Usage.InputSeconds), int64(result.Usage.OutputSeconds), int64(result.Usage.InputImageCount))
			}
		} else {
			var payload struct {
				Duration   int64  `json:"duration"`
				Resolution string `json:"resolution"`
			}
			if json.Unmarshal([]byte(payloadJSON), &payload) == nil {
				amount, priced = minimaxpricing.H3GenerationMilliCNY(payload.Resolution, 0, payload.Duration, 0)
			}
		}
	}
	if priced {
		metrics.PricedRequests++
		metrics.BackfilledPricedRequests++
		metrics.EstimatedCostMilliCNY += amount
	}
}
