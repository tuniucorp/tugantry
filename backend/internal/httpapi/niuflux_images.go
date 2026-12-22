package httpapi

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"os"

	"tugantry/backend/internal/niuflux"
	"tugantry/backend/internal/workspace"
)

type fluxImage struct {
	Index    int    `json:"index"`
	Filename string `json:"filename"`
	SHA      string `json:"sha256"`
	Bytes    int64  `json:"bytes"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
}

// Only unpublished parts from the server-generated manifest may be removed.
// Keep the manifest on a cleanup failure so the next worker can finish safely.
func (s *Server) cleanupFluxParts(ctx context.Context, j workspace.FluxJob) error {
	var saved fluxSnapshot
	if json.Unmarshal(j.Snapshot, &saved) != nil || saved.Result.Type != "application/zip" || !fluxDigest.MatchString(saved.Result.SHA) || len(saved.Images) < 2 || len(saved.Images) > 8 {
		return nil
	}
	for index, image := range saved.Images {
		if image.Index != index+1 || image.Filename != fmt.Sprintf("image-%02d.png", index+1) {
			return errors.New("invalid saved image manifest")
		}
	}
	key := "niuflux/" + j.ID + "/" + saved.Result.SHA
	for _, image := range saved.Images {
		if err := s.videoObjects.Delete(ctx, key+"-"+image.Filename); err != nil {
			return err
		}
	}
	return s.videoObjects.Delete(ctx, key)
}

// Validate the header before allocating pixels; a second complete read checks
// decoding, CRC, size and digest without extracting arbitrary archive paths.
func inspectFluxPNG(open func() (io.ReadCloser, error), expected niuflux.ImageSize) (string, int64, error) {
	if !niuflux.ValidImageSize(expected) {
		return "", 0, errors.New("invalid image dimensions")
	}
	r, err := open()
	if err != nil {
		return "", 0, err
	}
	config, err := png.DecodeConfig(io.LimitReader(r, 512<<20))
	r.Close()
	if err != nil || config.Width != expected.Width || config.Height != expected.Height {
		return "", 0, errors.New("invalid PNG dimensions")
	}
	r, err = open()
	if err != nil {
		return "", 0, err
	}
	defer r.Close()
	hash := sha256.New()
	const limit = int64(512 << 20)
	bounded := &io.LimitedReader{R: io.TeeReader(r, hash), N: limit + 1}
	if _, err = png.Decode(bounded); err != nil {
		return "", 0, err
	}
	if _, err = io.Copy(io.Discard, bounded); err != nil {
		return "", 0, err
	}
	size := limit + 1 - bounded.N
	if size > limit {
		return "", 0, errors.New("PNG size limit")
	}
	return hex.EncodeToString(hash.Sum(nil)), size, nil
}

func inspectFluxImages(file *os.File, job fluxSnapshot) ([]fluxImage, error) {
	count := job.Parameters.Count
	if count < 2 || count > 8 {
		return nil, errors.New("invalid image count")
	}
	archive, err := zip.NewReader(file, job.Result.Bytes)
	if err != nil || len(archive.File) != count {
		return nil, errors.New("invalid image archive")
	}
	expected := niuflux.ImageSize{Width: job.Parameters.Width, Height: job.Parameters.Height}
	var images []fluxImage
	var total uint64
	for index, entry := range archive.File {
		filename := fmt.Sprintf("image-%02d.png", index+1)
		total += entry.UncompressedSize64
		if entry.Name != filename || !entry.Mode().IsRegular() || entry.UncompressedSize64 == 0 || entry.UncompressedSize64 > 512<<20 || total > 512<<20 || entry.CompressedSize64 > uint64(job.Result.Bytes) {
			return nil, errors.New("invalid image entry")
		}
		digest, size, err := inspectFluxPNG(entry.Open, expected)
		if err != nil || uint64(size) != entry.UncompressedSize64 {
			return nil, errors.New("invalid archived PNG")
		}
		images = append(images, fluxImage{Index: index + 1, Filename: filename, SHA: digest, Bytes: size, Width: expected.Width, Height: expected.Height})
	}
	return images, nil
}
