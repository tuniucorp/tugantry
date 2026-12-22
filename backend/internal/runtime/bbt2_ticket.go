package runtime

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strconv"
	"strings"
	"time"
)

type SCMGitTicket struct {
	Principal      string
	RepositoryPath string
	Access         string
	ExpiresAt      time.Time
}

func validateSCMGitTicket(value string, secret []byte, now time.Time) (SCMGitTicket, bool) {
	parts := strings.Split(value, ".")
	if len(parts) != 6 || parts[0] != "v1" || parts[4] != "read" || len(secret) < 32 {
		return SCMGitTicket{}, false
	}
	expiresUnix, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || len(parts[1]) != 10 || expiresUnix < now.Unix() || expiresUnix > now.Unix()+90 {
		return SCMGitTicket{}, false
	}
	unsigned := strings.Join(parts[:5], ".")
	want := hmac.New(sha256.New, secret)
	_, _ = want.Write([]byte(unsigned))
	got, err := base64.RawURLEncoding.DecodeString(parts[5])
	if err != nil || !hmac.Equal(got, want.Sum(nil)) {
		return SCMGitTicket{}, false
	}
	principal, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return SCMGitTicket{}, false
	}
	repository, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil || len(principal) < 8 || len(principal) > 256 || strings.ContainsAny(string(principal), "\r\n\x00") {
		return SCMGitTicket{}, false
	}
	return SCMGitTicket{Principal: string(principal), RepositoryPath: string(repository), Access: "read", ExpiresAt: time.Unix(expiresUnix, 0)}, true
}
