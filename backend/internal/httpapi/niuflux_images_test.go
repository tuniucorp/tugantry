package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tugantry/backend/internal/config"
	"tugantry/backend/internal/niuflux"
	"tugantry/backend/internal/videoobjects"
	"tugantry/backend/internal/workspace"
)

func fluxImageCapsFixture(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("../niuflux/testdata/image-capabilities.json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
func fluxPNGFixture(t *testing.T, width, height, index int) []byte {
	t.Helper()
	var out bytes.Buffer
	picture := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			picture.SetNRGBA(x, y, color.NRGBA{R: uint8(index * 30), G: 96, B: 128, A: 255})
		}
	}
	if err := png.Encode(&out, picture); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}
func fluxArchiveFixture(t *testing.T, width, height, count int) []byte {
	t.Helper()
	var out bytes.Buffer
	archive := zip.NewWriter(&out)
	for i := 1; i <= count; i++ {
		entry, err := archive.Create(fmt.Sprintf("image-%02d.png", i))
		if err != nil {
			t.Fatal(err)
		}
		entry.Write(fluxPNGFixture(t, width, height, i))
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

type failingFluxStore struct {
	videoobjects.Store
	fail bool
}

func (s *failingFluxStore) Put(ctx context.Context, key string, reader io.Reader, size int64, mime string) error {
	if s.fail && strings.HasSuffix(key, "-image-02.png") {
		s.fail = false
		return errors.New("fixture object unavailable")
	}
	return s.Store.Put(ctx, key, reader, size, mime)
}

func TestFluxBatchDeliveryAtomicPublicationAndLostAck(t *testing.T) {
	ctx := context.Background()
	database := filepath.Join(t.TempDir(), "jobs.db")
	db, err := workspace.Open(database)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()
	objects, err := videoobjects.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := Server{cfg: config.Config{NiuFluxURL: testNiuFluxURL}, workspace: db, videoObjects: &failingFluxStore{Store: objects, fail: true}}
	j := workspace.FluxJob{ID: "job", Owner: "alice", State: "running", Proof: strings.Repeat("a", 64), Snapshot: []byte("{}")}
	if err = db.RegisterFlux(ctx, j); err != nil {
		t.Fatal(err)
	}
	payload := fluxArchiveFixture(t, 256, 256, 2)
	downloads, acks := 0, 0
	remoteState := "ready"
	original := fluxRequests
	defer func() { fluxRequests = original }()
	fluxRequests = &http.Client{Transport: fluxTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("X-NiuFlux-Delivery-Proof") != j.Proof {
			t.Fatal("missing per-job proof")
		}
		body := fmt.Sprintf(`{"id":%q,"kind":"image","state":%q,"parameters":{"count":2,"width":256,"height":256},"result":{"sha256":%q,"bytes":%d,"content_type":"application/zip"}}`, j.ID, remoteState, fluxHash(payload), len(payload))
		header := make(http.Header)
		if strings.HasSuffix(r.URL.Path, "/result") {
			downloads++
			body = string(payload)
			header.Set("Content-Type", "application/zip")
		}
		if strings.HasSuffix(r.URL.Path, "/ack") {
			acks++
			remoteState = "delivered"
			return nil, errors.New("lost acknowledgement response")
		}
		return &http.Response{StatusCode: 200, Header: header, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	if err = s.syncFlux(ctx, j); err == nil || acks != 0 {
		t.Fatal("partial save acknowledged", err)
	}
	saved, _ := db.FluxJob(ctx, j.Owner, j.ID)
	if saved.ObjectKey != "" {
		t.Fatal("published partial batch")
	}
	if err = s.syncFlux(ctx, j); err != nil || acks != 0 {
		t.Fatal("batch retry", err)
	}
	db.Close()
	db, err = workspace.Open(database)
	if err != nil {
		t.Fatal(err)
	}
	s.workspace = db
	if err = s.syncFlux(ctx, j); err == nil || acks != 1 {
		t.Fatal("lost ack not retained", err)
	}
	if err = s.syncFlux(ctx, j); err != nil || acks != 1 || downloads != 2 {
		t.Fatal("regenerated, redownloaded or re-acked after restart", err)
	}
	saved, _ = db.FluxJob(ctx, j.Owner, j.ID)
	if saved.State != "delivered" {
		t.Fatal(saved.State)
	}
	for _, owner := range []string{"alice", "bob"} {
		request := httptest.NewRequest("GET", "/result?image=1", nil)
		request.Header.Set("Range", "bytes=0-7")
		response := httptest.NewRecorder()
		s.fluxResult(response, request, owner, "jobs/job/result")
		if owner == "bob" {
			if response.Code != 404 {
				t.Fatal("cross employee image read")
			}
			continue
		}
		if response.Code != 206 || response.Header().Get("Content-Type") != "image/png" || !bytes.Equal(response.Body.Bytes(), []byte("\x89PNG\r\n\x1a\n")) {
			t.Fatal("wrong individual image or range", response.Code)
		}
	}
	for _, index := range []string{"0", "3", "-1", "outside"} {
		response := httptest.NewRecorder()
		s.fluxResult(response, httptest.NewRequest("GET", "/result?image="+index, nil), j.Owner, "jobs/job/result")
		if response.Code != 404 {
			t.Fatal("invalid image index accepted", index)
		}
	}
	publishedKey := saved.ObjectKey
	for _, terminal := range []string{"expired", "cancelled", "failed"} {
		j = workspace.FluxJob{ID: "abandoned-" + terminal, Owner: "alice", State: "running", Proof: strings.Repeat("a", 64), Snapshot: []byte("{}")}
		if err = db.RegisterFlux(ctx, j); err != nil {
			t.Fatal(err)
		}
		s.videoObjects = &failingFluxStore{Store: objects, fail: true}
		remoteState = "ready"
		if err = s.syncFlux(ctx, j); err == nil {
			t.Fatal("expected partial upload")
		}
		key := "niuflux/" + j.ID + "/" + fluxHash(payload) + "-image-01.png"
		part, err := objects.Open(ctx, key, nil)
		if err != nil {
			t.Fatal("missing partial fixture", err)
		}
		part.Body.Close()
		db.Close()
		db, err = workspace.Open(database)
		if err != nil {
			t.Fatal(err)
		}
		s.workspace = db
		remoteState = terminal
		if err = s.syncFlux(ctx, j); err != nil {
			t.Fatal("partial cleanup after restart", err)
		}
		if _, err = objects.Open(ctx, key, nil); err != videoobjects.ErrNotFound {
			t.Fatal("abandoned part not cleaned", err)
		}
		if acks != 1 {
			t.Fatal("acknowledged abandoned batch")
		}
	}
	published, err := objects.Open(ctx, publishedKey, nil)
	if err != nil {
		t.Fatal("cleanup removed delivered media", err)
	}
	published.Body.Close()
}

func TestFluxRejectsInvalidImageArchives(t *testing.T) {
	for _, scenario := range []string{"missing", "duplicate", "traversal", "bad-png", "wrong-size", "crc", "oversize"} {
		t.Run(scenario, func(t *testing.T) {
			var out bytes.Buffer
			archive := zip.NewWriter(&out)
			count := 2
			if scenario == "missing" {
				count = 1
			}
			for i := 1; i <= count; i++ {
				name := fmt.Sprintf("image-%02d.png", i)
				if i == 2 && scenario == "duplicate" {
					name = "image-01.png"
				}
				if i == 2 && scenario == "traversal" {
					name = "../image-02.png"
				}
				data := fluxPNGFixture(t, 256, 256, i)
				if i == 2 && scenario == "bad-png" {
					data = []byte("not a PNG")
				}
				if i == 2 && scenario == "wrong-size" {
					data = fluxPNGFixture(t, 288, 256, i)
				}
				if i == 2 && scenario == "crc" {
					data[bytes.Index(data, []byte("IDAT"))+8] ^= 1
				}
				entry, _ := archive.Create(name)
				entry.Write(data)
			}
			archive.Close()
			raw := out.Bytes()
			if scenario == "oversize" {
				offset := bytes.Index(raw, []byte("PK\x01\x02"))
				binary.LittleEndian.PutUint32(raw[offset+24:], 600<<20)
			}
			file, err := os.CreateTemp(t.TempDir(), "archive")
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			file.Write(raw)
			job := fluxSnapshot{}
			job.Result.Bytes = int64(len(raw))
			job.Parameters.Count = 2
			job.Parameters.Width = 256
			job.Parameters.Height = 256
			if _, err = inspectFluxImages(file, job); err == nil {
				t.Fatal("accepted invalid archive", scenario)
			}
		})
	}
}

func TestFluxChatBatchWireKeepsExactImageFields(t *testing.T) {
	count, width, height := 8, 960, 1280
	p := fluxChatPayload{Kind: "image", Prompt: "poster", Resolution: "custom"}
	raw := p.wireBody()
	p.ImageSize = nil
	if string(raw) != `{"kind":"image","prompt":"poster","resolution":"custom"}` {
		t.Fatal("changed old wire")
	}
	p.Image = &niuflux.ImageRequest{Resolution: "custom", Count: &count, Width: &width, Height: &height}
	p.ImageSize = &niuflux.ImageSize{Width: width, Height: height}
	if string(p.wireBody()) != `{"count":8,"height":1280,"kind":"image","prompt":"poster","resolution":"custom","width":960}` {
		t.Fatal("wrong custom wire", string(p.wireBody()))
	}
	p.Resolution = "1536"
	p.Image = &niuflux.ImageRequest{Resolution: "1536", Count: &count, AspectRatio: "16:9"}
	if string(p.wireBody()) != `{"aspect_ratio":"16:9","count":8,"kind":"image","prompt":"poster","resolution":"1536"}` {
		t.Fatal("mixed preset and actual dimensions", string(p.wireBody()))
	}
	var decoded map[string]any
	if json.Unmarshal(raw, &decoded) != nil || len(decoded) != 3 {
		t.Fatal("invalid wire")
	}
}
