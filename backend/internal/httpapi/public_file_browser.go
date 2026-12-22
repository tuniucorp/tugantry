package httpapi

import (
	"net/http"
	"net/url"
	"strings"
)

func (s *Server) publicFileBrowserRequest(r *http.Request) bool {
	host := (&url.URL{Host: r.Host}).Hostname()
	for _, origin := range append([]string{s.cfg.PublicAccessURL}, s.cfg.PublicAccessAliases...) {
		target, err := url.Parse(origin)
		if err == nil && target.Hostname() != "" && strings.EqualFold(strings.TrimSuffix(host, "."), strings.TrimSuffix(target.Hostname(), ".")) {
			return true
		}
	}
	return false
}
