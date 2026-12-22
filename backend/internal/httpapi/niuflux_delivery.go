package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"tugantry/backend/internal/niuflux"
	"tugantry/backend/internal/videoobjects"
	"tugantry/backend/internal/workspace"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var mediaStreamBufferPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 256*1024)
		return &buf
	},
}

func copyMediaStream(dst io.Writer, src io.Reader) (int64, error) {
	bufPtr := mediaStreamBufferPool.Get().(*[]byte)
	defer mediaStreamBufferPool.Put(bufPtr)
	return io.CopyBuffer(dst, src, *bufPtr)
}

func mediaETag(sha string) string {
	sha = strings.TrimSpace(strings.ToLower(sha))
	if len(sha) != 64 {
		return ""
	}
	for i := 0; i < len(sha); i++ {
		c := sha[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return ""
		}
	}
	return `"` + sha + `"`
}

func resolveFluxRange(r *http.Request, size int64, etag string) (*videoobjects.ByteRange, error) {
	rangeHeader := r.Header.Get("Range")
	if rangeHeader == "" {
		return nil, nil
	}
	if ifRange := strings.TrimSpace(r.Header.Get("If-Range")); ifRange != "" {
		if etag == "" || ifRange != etag {
			return nil, nil
		}
	}
	return parseSingleRange(rangeHeader, size)
}

func matchesIfNoneMatch(header, etag string) bool {
	if etag == "" || strings.TrimSpace(header) == "" {
		return false
	}
	for _, part := range strings.Split(header, ",") {
		candidate := strings.TrimSpace(part)
		if candidate == "*" {
			return true
		}
		candidate = strings.TrimPrefix(candidate, "W/")
		if candidate == etag {
			return true
		}
	}
	return false
}

func writeFluxHeaders(w http.ResponseWriter, mime, filename, etag string, contentLength, totalSize int64, ran *videoobjects.ByteRange) int {
	w.Header().Set("Content-Type", mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", fmt.Sprintf("inline; filename=%q", filename))
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	if etag != "" {
		w.Header().Set("ETag", etag)
	}
	w.Header().Set("Content-Length", strconv.FormatInt(contentLength, 10))
	if ran != nil {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", ran.Start, ran.End, totalSize))
		return http.StatusPartialContent
	}
	return http.StatusOK
}

func (s *Server) fluxEndpoint() string {
	if s == nil {
		return ""
	}
	base := strings.TrimRight(strings.TrimSpace(s.cfg.NiuFluxURL), "/")
	if base == "" {
		return ""
	}
	return base + "/"
}

var fluxDigest = regexp.MustCompile("^[a-f0-9]{64}$")

type fluxSnapshot struct {
	ID         string          `json:"id"`
	State      string          `json:"state"`
	Kind       string          `json:"kind"`
	Error      *string         `json:"error,omitempty"`
	Progress   json.RawMessage `json:"progress,omitempty"`
	Parameters struct {
		Count  int `json:"count"`
		Width  int `json:"width"`
		Height int `json:"height"`
	} `json:"parameters"`
	Images []fluxImage `json:"images,omitempty"`
	Result struct {
		SHA   string `json:"sha256"`
		Bytes int64  `json:"bytes"`
		Type  string `json:"content_type"`
	} `json:"result"`
}

func fluxCanonicalJSON(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var value any
	if json.Unmarshal(trimmed, &value) != nil {
		return string(trimmed)
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return string(trimmed)
	}
	return string(canonical)
}

func fluxActiveSnapshotChanged(prevRaw, nextRaw []byte) bool {
	var prev, next fluxSnapshot
	if json.Unmarshal(prevRaw, &prev) != nil || json.Unmarshal(nextRaw, &next) != nil {
		return !bytes.Equal(prevRaw, nextRaw)
	}
	prevErr, nextErr := "", ""
	if prev.Error != nil {
		prevErr = *prev.Error
	}
	if next.Error != nil {
		nextErr = *next.Error
	}
	return prev.State != next.State || prevErr != nextErr || fluxCanonicalJSON(prev.Progress) != fluxCanonicalJSON(next.Progress)
}

func (s *Server) fluxWorkerRequest(ctx context.Context, method, path, proof string, body []byte) (*http.Response, error) {
	endpoint := s.fluxEndpoint()
	if endpoint == "" {
		return nil, errors.New("niuflux not configured")
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-NiuFlux-Delivery-Proof", proof)
	req.Header.Set("Authorization", "Bearer "+os.Getenv("NIUFLUX_DELIVERY_TOKEN"))
	req.Header.Set("Content-Type", "application/json")
	res, err := fluxRequests.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != 200 {
		res.Body.Close()
		return nil, fmt.Errorf("delivery HTTP %d", res.StatusCode)
	}
	return res, nil
}
func (s *Server) StartFluxJobs(ctx context.Context) {
	if !s.fluxEnabled() {
		return
	}
	if s.cfg.NiuFluxChatEnabled() {
		go s.runFluxSubmissions(ctx)
	}
	go func() {
		failures := map[string]bool{}
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				jobs, err := s.workspace.FluxJobs(ctx, "")
				if err != nil {
					continue
				}
				for _, j := range jobs {
					if ctx.Err() != nil {
						return
					}
					if err := s.syncFlux(ctx, j); err != nil {
						if !failures[j.ID] && ctx.Err() == nil {
							slog.WarnContext(ctx, "NiuFlux delivery awaiting retry", "job_id", j.ID)
						}
						failures[j.ID] = true
					} else {
						delete(failures, j.ID)
					}
				}
			}
		}
	}()
}
func (s *Server) fluxEnabled() bool {
	return s.fluxEndpoint() != "" && os.Getenv("NIUFLUX_ENABLED") == "true" && len(os.Getenv("NIUFLUX_DELIVERY_TOKEN")) >= 32 && s.videoObjects != nil && s.workspace != nil && s.niuFluxDelegate != nil
}
func (s *Server) syncFlux(ctx context.Context, j workspace.FluxJob) error {
	name := "niuflux/" + j.ID
	claim, cancelClaim := context.WithTimeout(ctx, 250*time.Millisecond)
	owner, err := s.workspace.AcquireControlLease(claim, name, 12*time.Minute)
	cancelClaim()
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return nil
	}
	if err != nil {
		return err
	}
	defer s.workspace.ReleaseControlLease(ctx, name, owner)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	j, err = s.workspace.FluxJob(ctx, j.Owner, j.ID)
	if err != nil {
		return err
	}
	switch j.State {
	case "delivered", "expired", "failed", "cancelled":
		return nil
	}
	path := "jobs/" + j.ID
	res, err := s.fluxWorkerRequest(ctx, "GET", path, j.Proof, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 256<<10))
	if err != nil {
		return err
	}
	var job fluxSnapshot
	if err = json.Unmarshal(raw, &job); err != nil || job.ID != j.ID {
		return errors.New("invalid job status")
	}
	if j.ObjectKey != "" {
		if job.State != "delivered" && job.State != "expired" {
			var saved fluxSnapshot
			if err = json.Unmarshal(j.Snapshot, &saved); err != nil {
				return err
			}
			body, _ := json.Marshal(map[string]string{"sha256": saved.Result.SHA})
			ack, err := s.fluxWorkerRequest(ctx, "POST", path+"/ack", j.Proof, body)
			if err != nil {
				return err
			}
			ack.Body.Close()
		}
		j.State = "delivered"
		return s.recordFluxDelivery(ctx, j)
	}
	if job.State == j.State && job.State != "ready" {
		if !fluxActiveSnapshotChanged(j.Snapshot, raw) {
			return nil
		}
		j.Snapshot = raw
		return s.recordFluxDelivery(ctx, j)
	}
	if job.State == "expired" || job.State == "cancelled" || job.State == "failed" || job.State == "delivered" {
		if err := s.cleanupFluxParts(ctx, j); err != nil {
			return err
		}
	}
	j.Snapshot = raw
	j.State = job.State
	if job.State == "ready" {
		mime := map[string]string{"image": "image/png", "video": "video/mp4"}[job.Kind]
		if job.Kind == "image" {
			if job.Parameters.Count < 0 || job.Parameters.Count > 8 {
				return errors.New("invalid result count")
			}
			if job.Parameters.Count > 1 {
				mime = "application/zip"
			}
		}
		if mime == "" || mime != job.Result.Type || job.Result.Bytes <= 0 || job.Result.Bytes > 512<<20 || !fluxDigest.MatchString(job.Result.SHA) {
			return errors.New("invalid result")
		}
		res, err := s.fluxWorkerRequest(ctx, "GET", path+"/result", j.Proof, nil)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if res.Header.Get("Content-Type") != mime {
			return errors.New("invalid media type")
		}
		f, err := os.CreateTemp("", "niuflux-media-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		defer f.Close()
		hash := sha256.New()
		n, err := io.Copy(io.MultiWriter(f, hash), io.LimitReader(res.Body, job.Result.Bytes+1))
		if err != nil || n != job.Result.Bytes || hex.EncodeToString(hash.Sum(nil)) != job.Result.SHA {
			return errors.New("invalid result digest")
		}
		if _, err = f.Seek(0, 0); err != nil {
			return err
		}
		j.ObjectKey = "niuflux/" + j.ID + "/" + job.Result.SHA
		if mime == "application/zip" {
			images, err := inspectFluxImages(f, job)
			if err != nil {
				return err
			}
			archive, err := zip.NewReader(f, job.Result.Bytes)
			if err != nil {
				return err
			}
			// Persist only the local manifest; never disclose private object keys.
			var snapshot map[string]json.RawMessage
			if json.Unmarshal(raw, &snapshot) != nil {
				return errors.New("invalid snapshot")
			}
			snapshot["images"], _ = json.Marshal(images)
			j.Snapshot, err = json.Marshal(snapshot)
			if err != nil {
				return err
			}
			// Record cleanup/recovery metadata before uploading, without publishing
			// an object key that a reader or the ack path could mistake as complete.
			key := j.ObjectKey
			j.ObjectKey = ""
			if err = s.recordFluxDelivery(ctx, j); err != nil {
				return err
			}
			j.ObjectKey = key
			for index, image := range images {
				entry, err := archive.File[index].Open()
				if err != nil {
					return err
				}
				err = s.videoObjects.Put(ctx, key+"-"+image.Filename, entry, image.Bytes, "image/png")
				entry.Close()
				if err != nil {
					return err
				}
			}
		} else if mime == "image/png" && (job.Parameters.Width != 0 || job.Parameters.Height != 0) {
			_, size, err := inspectFluxPNG(func() (io.ReadCloser, error) { return os.Open(f.Name()) }, niuflux.ImageSize{Width: job.Parameters.Width, Height: job.Parameters.Height})
			if err != nil || size != n {
				return errors.New("invalid PNG result")
			}
		}
		if err = s.videoObjects.Put(ctx, j.ObjectKey, f, n, mime); err != nil {
			return err
		}
	}
	return s.recordFluxDelivery(ctx, j)
}
func (s *Server) fluxResult(w http.ResponseWriter, r *http.Request, owner, path string) {
	id := strings.Split(path, "/")[1]
	j, err := s.workspace.FluxJob(r.Context(), owner, id)
	if err != nil || j.ObjectKey == "" {
		http.NotFound(w, r)
		return
	}
	var job fluxSnapshot
	if json.Unmarshal(j.Snapshot, &job) != nil {
		http.Error(w, "invalid metadata", 500)
		return
	}
	key, mime, size, sha := j.ObjectKey, job.Result.Type, job.Result.Bytes, job.Result.SHA
	filename := map[string]string{"image/png": "image.png", "video/mp4": "video.mp4", "application/zip": "images.zip"}[mime]
	if value := r.URL.Query().Get("image"); value != "" {
		index, err := strconv.Atoi(value)
		if err != nil || index < 1 || index > len(job.Images) || job.Kind != "image" || job.Result.Type != "application/zip" {
			http.NotFound(w, r)
			return
		}
		image := job.Images[index-1]
		if image.Index != index || image.Filename != fmt.Sprintf("image-%02d.png", index) {
			http.NotFound(w, r)
			return
		}
		key, mime, size, sha, filename = j.ObjectKey+"-"+image.Filename, "image/png", image.Bytes, image.SHA, image.Filename
	}
	etag := mediaETag(sha)
	ran, err := resolveFluxRange(r, size, etag)
	if err != nil {
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && ran == nil && matchesIfNoneMatch(r.Header.Get("If-None-Match"), etag) {
		w.Header().Set("Cache-Control", "private, max-age=3600")
		w.Header().Set("ETag", etag)
		w.Header().Set("Accept-Ranges", "bytes")
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if r.Method == http.MethodHead && size > 0 {
		contentLength := size
		if ran != nil {
			contentLength = ran.End - ran.Start + 1
		}
		w.WriteHeader(writeFluxHeaders(w, mime, filename, etag, contentLength, size, ran))
		return
	}
	obj, err := s.videoObjects.Open(r.Context(), key, ran)
	if err != nil {
		http.Error(w, "media unavailable", http.StatusServiceUnavailable)
		return
	}
	defer obj.Body.Close()
	w.WriteHeader(writeFluxHeaders(w, mime, filename, etag, obj.Size, size, ran))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = copyMediaStream(w, obj.Body)
}
