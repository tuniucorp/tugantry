package dreamina

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var unsafeValue = regexp.MustCompile(`[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]`)

type Request struct {
	Action        string
	Args          []string
	Paid          bool
	Summary, Hash string
}

var readFlags = map[string]map[string]bool{
	"user_credit":  {},
	"list_task":    {"gen_status": true, "gen_task_type": true, "limit": true, "offset": true, "submit_id": true},
	"query_result": {"submit_id": true},
}
var paidFlags = map[string]map[string]bool{
	"text2image": {"prompt": true, "session": true, "ratio": true, "resolution_type": true, "model_version": true, "generate_num": true, "poll": true},
	"text2video": {"prompt": true, "session": true, "duration": true, "ratio": true, "video_resolution": true, "model_version": true, "poll": true},
}

func Validate(argv []string) (Request, error) {
	if len(argv) < 1 || len(argv) > 24 {
		return Request{}, errors.New("invalid arguments")
	}
	action := argv[0]
	allowed, readOnly := readFlags[action]
	if !readOnly {
		allowed = paidFlags[action]
	}
	if allowed == nil {
		return Request{}, errors.New("unsupported action")
	}
	values := map[string]string{}
	for _, arg := range argv[1:] {
		if len(arg) > 4096 || !strings.HasPrefix(arg, "--") || !strings.Contains(arg, "=") {
			return Request{}, errors.New("flags must use --name=value")
		}
		parts := strings.SplitN(strings.TrimPrefix(arg, "--"), "=", 2)
		if !allowed[parts[0]] || len(parts[1]) == 0 || len(parts[1]) > 4096 || unsafeValue.MatchString(parts[1]) {
			return Request{}, fmt.Errorf("invalid flag %s", parts[0])
		}
		values[parts[0]] = parts[1]
	}
	if action == "query_result" && values["submit_id"] == "" {
		return Request{}, errors.New("submit_id is required")
	}
	if !readOnly && strings.TrimSpace(values["prompt"]) == "" {
		return Request{}, errors.New("prompt is required")
	}
	if poll := values["poll"]; poll != "" {
		n, err := strconv.Atoi(poll)
		if err != nil || n < 0 || n > 30 {
			return Request{}, errors.New("poll must be 0-30")
		}
	}
	if n := values["generate_num"]; n != "" {
		value, err := strconv.Atoi(n)
		if err != nil || value < 1 || value > 10 {
			return Request{}, errors.New("generate_num must be 1-10")
		}
	}
	canonical := strings.Join(argv, "\x00")
	sum := sha256.Sum256([]byte(canonical))
	summary := action
	for _, key := range []string{"model_version", "resolution_type", "video_resolution", "ratio", "duration", "generate_num"} {
		if values[key] != "" {
			summary += " " + key + "=" + values[key]
		}
	}
	return Request{Action: action, Args: append([]string(nil), argv...), Paid: !readOnly, Summary: summary, Hash: hex.EncodeToString(sum[:])}, nil
}
