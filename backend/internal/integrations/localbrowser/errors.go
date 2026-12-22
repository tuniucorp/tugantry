package localbrowser

import (
	"context"
	"errors"
	"net"
)

// Only these fixed codes may cross the connector/Runtime boundary. Never expose
// an upstream error string: it can contain page contents, URLs or credentials.
type callError struct{ code, stage string }

func (e *callError) Error() string { return e.code }

func ErrorCode(err error) string {
	var failure *callError
	if errors.As(err, &failure) {
		return failure.code
	}
	if errors.Is(err, ErrInvalid) {
		return "invalid_local_browser_request"
	}
	return "local_browser_unavailable"
}

func ErrorStage(err error) string {
	var failure *callError
	if errors.As(err, &failure) {
		return failure.stage
	}
	if errors.Is(err, ErrInvalid) {
		return "validation"
	}
	return "endpoint"
}

func browserTransportFailure(err error) error {
	code := "local_browser_transport_failed"
	var networkError net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &networkError) && networkError.Timeout() {
		code = "local_browser_timeout"
	}
	return &callError{code: code, stage: "transport"}
}

func browserFailure(code string) error {
	switch code {
	case "browser_operation_unsupported", "browser_element_not_found", "browser_element_ambiguous", "browser_selector_invalid",
		"browser_element_not_visible", "browser_element_covered", "browser_frame_changed",
		"browser_option_state_unverifiable", "browser_option_state_not_updated", "browser_timeout", "browser_target_closed",
		"browser_busy", "browser_not_installed", "browser_launch_failed", "browser_command_failed",
		"browser_output_too_large", "browser_transport_failed", "browser_authorization_failed", "browser_unavailable",
		"browser_task_scope_required", "browser_task_page_unavailable", "browser_recovery_required", "browser_download_invalid":
		return &callError{code: "local_" + code, stage: "connector_response"}
	case "invalid_browser_response":
		return &callError{code: "local_browser_invalid_response", stage: "connector_response"}
	case "timeout": // Compatibility with older connectors; the result may be unknown.
		return &callError{code: "local_browser_timeout", stage: "connector_response"}
	default:
		return &callError{code: "local_browser_command_failed", stage: "connector_response"}
	}
}
