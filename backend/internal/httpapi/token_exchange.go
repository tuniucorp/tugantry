package httpapi

import "strings"

// tokenExchangeReason maps a DelegateResourceToken error to a fixed diagnostic
// label. The raw error can wrap transport text or token fragments and must
// never be logged or returned to the Runtime; only this label is emitted.
func tokenExchangeReason(err error) string {
	if err == nil {
		return "empty_delegated_token"
	}
	message := err.Error()
	const httpPrefix = "token exchange returned HTTP "
	if i := strings.Index(message, httpPrefix); i >= 0 {
		code := message[i+len(httpPrefix):]
		if end := strings.IndexAny(code, " \t\r\n"); end >= 0 {
			code = code[:end]
		}
		if code != "" && strings.Trim(code, "0123456789") == "" {
			return "token_exchange_http_" + code
		}
		return "token_exchange_http"
	}
	for _, reason := range []string{
		"delegated token client role missing",
		"delegated token authorized party mismatch",
		"delegated token employee claims mismatch",
		"delegated token employee uid missing",
		"delegated token employee uid invalid",
		"delegated token identity or audience mismatch",
		"delegated token lifetime is invalid",
		"delegated token expiry is invalid",
		"invalid token exchange response",
		"verify delegated access token",
		"exchange delegated token",
		"refresh OIDC source token",
	} {
		if strings.Contains(message, reason) {
			return strings.ReplaceAll(reason, " ", "_")
		}
	}
	return "unknown"
}
