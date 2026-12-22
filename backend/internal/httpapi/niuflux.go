package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"tugantry/backend/internal/workspace"
)

var fluxKey = regexp.MustCompile("^[a-zA-Z0-9_.:-]{1,128}$")
var fluxJobPath = regexp.MustCompile("^jobs/[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}(/result|/cancel)?$")
var fluxRequests = &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// A receipt links a validated remote job and a server-only delivery proof.
func readFluxReceipt(res *http.Response, owner string) (workspace.FluxJob, error) {
	const limit = 256 << 10
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	var j fluxSnapshot
	if err != nil || len(raw) > limit || json.Unmarshal(raw, &j) != nil || !fluxJobPath.MatchString("jobs/"+j.ID) || strings.Contains(j.ID, "/") {
		return workspace.FluxJob{}, errors.New("invalid generation receipt")
	}
	proof := res.Header.Get("X-NiuFlux-Delivery-Proof")
	if !fluxDigest.MatchString(proof) {
		return workspace.FluxJob{}, errors.New("missing delivery receipt")
	}
	return workspace.FluxJob{Owner: owner, ID: j.ID, State: j.State, Snapshot: raw, Proof: proof}, nil
}
