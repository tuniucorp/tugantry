package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

var publishedFilePath = regexp.MustCompile(`^generated/artifacts/[a-f0-9]{32}/([A-Za-z0-9_-]+)-[a-f0-9]{16}(\.[a-z0-9]{0,11})?$`)

func safeDownloadName(name string, maxBytes int) bool {
	if name == "" || len(name) > maxBytes || !utf8.ValidString(name) || strings.TrimSpace(name) != name ||
		strings.HasPrefix(name, ".") || strings.ContainsAny(name, "<>:\"/\\|?*") {
		return false
	}
	for _, char := range name {
		if unicode.IsControl(char) || char >= '\u202a' && char <= '\u202e' || char >= '\u2066' && char <= '\u2069' {
			return false
		}
	}
	return true
}

// The publisher reserves --n- for the NFC name hash whenever the original
// basename cannot be stored verbatim. The final hash versions the file bytes.
func publishedDownloadName(relative, name string) bool {
	if !safeDownloadName(name, 255) {
		return false
	}
	match := publishedFilePath.FindStringSubmatch(relative)
	if match == nil {
		return false
	}
	stem, extension := match[1], match[2]
	marker := strings.LastIndex(stem, "--n-")
	if marker < 0 {
		return name == stem+extension
	}
	digest := sha256.Sum256([]byte(norm.NFC.String(name)))
	return stem[marker+len("--n-"):] == hex.EncodeToString(digest[:8]) &&
		extension == publishedExtension(name)
}

// Match the publisher's lower-case ASCII extension (up to 12 bytes including the dot).
func publishedExtension(name string) string {
	extension := strings.Map(func(r rune) rune {
		if r == '.' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, strings.ToLower(path.Ext(name)))
	return extension[:min(12, len(extension))]
}

func documentDownloadName(r *http.Request) (string, error) {
	values, present := r.URL.Query()["downloadName"]
	if !present {
		return "", nil
	}
	_, relative, canonical := cleanProjectFilePath(strings.TrimPrefix(r.URL.Path, "/api/v1/files/"))
	if !canonical {
		return "", nil
	}
	if r.Method == http.MethodGet && len(values) == 1 && publishedDownloadName(relative, values[0]) {
		return values[0], nil
	}
	return "", nil
}

func applyDocumentDownloadName(response *http.Response, name string) {
	if name == "" || response.StatusCode < 200 || response.StatusCode >= 300 {
		return
	}
	disposition, _, err := mime.ParseMediaType(response.Header.Get("Content-Disposition"))
	if err != nil || disposition != "inline" && disposition != "attachment" {
		disposition = "inline"
	}
	// RFC 5987 encoding preserves Chinese in the browser's PDF download toolbar
	// as well as Word downloads. Never concatenate untrusted text into a header.
	response.Header.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
}
