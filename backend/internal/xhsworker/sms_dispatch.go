package xhsworker

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

// SMSDispatch is a public summary, never the private upstream diagnostic record.
type SMSDispatch struct {
	State        string `json:"state"`
	Phase        string `json:"phase"`
	Reason       string `json:"reason,omitempty"`
	UpstreamCode *int   `json:"upstreamCode,omitempty"`
	Message      string `json:"message,omitempty"`
}

var smsSummaryChars = regexp.MustCompile(`^[\p{Han}A-Za-z ,.!?;:()'"\-\[\]，。！？；：、（）]*$`)
var smsSummaryPrivate = regexp.MustCompile(`(?i)token|cookie|authorization|bearer|session|password|secret|\botp\b|api *key|access *key|令牌|密钥|密码|会话标识|凭证|口令|签名|[A-Za-z]{20,}|[A-Za-z\p{Han}][A-Za-z\p{Han}-]*\.[A-Za-z\p{Han}]`)

// Public validates independently of Python/Node. Invalid optional metadata grants
// no input permission and must not invalidate a separately completed login.
func (d *SMSDispatch) Public() *SMSDispatch {
	if d == nil || (d.Phase != "init" && d.Phase != "send") {
		return nil
	}
	v := *d
	if v.UpstreamCode != nil && (int64(*v.UpstreamCode) < -2147483648 || int64(*v.UpstreamCode) > 2147483647) {
		return nil
	}
	switch v.State {
	case "pending", "accepted":
		if v.Reason != "" || v.Message != "" || v.UpstreamCode != nil || v.State == "accepted" && v.Phase != "send" {
			return nil
		}
	case "rejected":
		if v.UpstreamCode == nil || *v.UpstreamCode == 0 || (v.Reason != "daily_limit" && v.Reason != "upstream_rejected") {
			return nil
		}
		plain := strings.ReplaceAll(v.Message, "【已隐藏】", "")
		if !utf8.ValidString(v.Message) || len(v.Message) > 240 || strings.TrimSpace(v.Message) != v.Message || !smsSummaryChars.MatchString(plain) || smsSummaryPrivate.MatchString(plain) || strings.Trim(plain, " ,.!?;:()'\"-[]，。！？；：、（）") == "" {
			v.Message = ""
		}
		if v.Reason == "daily_limit" && (*v.UpstreamCode != 40012 || v.Message != "Exceeded today's SMS limit.") {
			v.Reason = "upstream_rejected"
		}
	case "unknown":
		if (v.Reason != "http_error" && v.Reason != "network_error" && v.Reason != "response_unavailable") || v.Message != "" || v.UpstreamCode != nil {
			return nil
		}
	default:
		return nil
	}
	return &v
}

func (d *SMSDispatch) UnmarshalJSON(data []byte) error {
	type wire SMSDispatch
	var v wire
	*d = SMSDispatch{}
	if json.Unmarshal(data, &v) == nil {
		if safe := (*SMSDispatch)(&v).Public(); safe != nil {
			*d = *safe
		}
	}
	return nil
}
