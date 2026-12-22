package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"time"
)

const VideoPipelineVersion = "video-semantic-v2-volc-ark"

type VideoAsset struct {
	ID              string `json:"id"`
	Filename        string `json:"filename"`
	MIMEType        string `json:"mimeType"`
	SizeBytes       int64  `json:"sizeBytes"`
	SHA256          string `json:"sha256,omitempty"`
	ObjectKey       string `json:"-"`
	DurationMS      int64  `json:"durationMs"`
	Width           int    `json:"width"`
	Height          int    `json:"height"`
	Status          string `json:"status"`
	PipelineVersion string `json:"pipelineVersion"`
	ErrorCode       string `json:"errorCode,omitempty"`
	CreatedAt       string `json:"createdAt"`
	UpdatedAt       string `json:"updatedAt"`
}

type VideoJob struct {
	ID, AssetID, Owner, Status, Stage, LeaseOwner, ErrorCode string
	Attempts                                                 int
}

type VideoSegment struct {
	ID              string    `json:"id"`
	AssetID         string    `json:"assetId"`
	Ordinal         int       `json:"ordinal"`
	StartMS         int64     `json:"startMs"`
	EndMS           int64     `json:"endMs"`
	Title           string    `json:"title"`
	Summary         string    `json:"summary"`
	Transcript      string    `json:"transcript,omitempty"`
	OCRText         string    `json:"ocrText,omitempty"`
	Labels          []string  `json:"labels"`
	VisualEmbedding []float64 `json:"-"`
	TextEmbedding   []float64 `json:"-"`
	Confidence      float64   `json:"confidence"`
	SemanticGroup   string    `json:"semanticGroup,omitempty"`
}

type VideoSearchResult struct {
	VideoSegment
	Filename string  `json:"filename"`
	Score    float64 `json:"score"`
}

func (s *Store) CreateVideoAsset(ctx context.Context, owner, filename, mimeType string, size int64, digest, objectKey string) (VideoAsset, bool, error) {
	owner, filename, mimeType, digest, objectKey = strings.TrimSpace(owner), strings.TrimSpace(filename), strings.TrimSpace(mimeType), strings.ToLower(strings.TrimSpace(digest)), strings.TrimSpace(objectKey)
	if owner == "" || filename == "" || len(filename) > 240 || mimeType == "" || size <= 0 || len(digest) != 64 || objectKey == "" {
		return VideoAsset{}, false, errors.New("invalid video asset")
	}
	if existing, err := s.videoAssetByDigest(ctx, owner, digest); err == nil {
		return existing, false, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return VideoAsset{}, false, err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	asset := VideoAsset{ID: randomID(), Filename: filename, MIMEType: mimeType, SizeBytes: size, SHA256: digest, ObjectKey: objectKey, Status: "queued", PipelineVersion: VideoPipelineVersion, CreatedAt: now, UpdatedAt: now}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return VideoAsset{}, false, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO video_assets(id,owner,filename,mime_type,size_bytes,sha256,object_key,status,pipeline_version,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, asset.ID, owner, filename, mimeType, size, digest, objectKey, asset.Status, asset.PipelineVersion, now, now); err != nil {
		return VideoAsset{}, false, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO video_jobs(id,asset_id,owner,status,stage,created_at,updated_at) VALUES(?,?,?,?,?,?,?)`, randomID(), asset.ID, owner, "queued", "probe", now, now); err != nil {
		return VideoAsset{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return VideoAsset{}, false, err
	}
	return asset, true, nil
}

func (s *Store) videoAssetByDigest(ctx context.Context, owner, digest string) (VideoAsset, error) {
	return s.scanVideoAsset(s.db.QueryRowContext(ctx, `SELECT id,filename,mime_type,size_bytes,sha256,object_key,duration_ms,width,height,status,pipeline_version,error_code,created_at,updated_at FROM video_assets WHERE owner=? AND sha256=? AND pipeline_version=?`, owner, digest, VideoPipelineVersion))
}

func (s *Store) VideoAsset(ctx context.Context, owner, id string) (VideoAsset, error) {
	return s.scanVideoAsset(s.db.QueryRowContext(ctx, `SELECT id,filename,mime_type,size_bytes,sha256,object_key,duration_ms,width,height,status,pipeline_version,error_code,created_at,updated_at FROM video_assets WHERE owner=? AND id=?`, owner, id))
}

func (s *Store) scanVideoAsset(row *sql.Row) (VideoAsset, error) {
	var asset VideoAsset
	err := row.Scan(&asset.ID, &asset.Filename, &asset.MIMEType, &asset.SizeBytes, &asset.SHA256, &asset.ObjectKey, &asset.DurationMS, &asset.Width, &asset.Height, &asset.Status, &asset.PipelineVersion, &asset.ErrorCode, &asset.CreatedAt, &asset.UpdatedAt)
	return asset, err
}

func (s *Store) ListVideoAssets(ctx context.Context, owner string) ([]VideoAsset, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,filename,mime_type,size_bytes,sha256,object_key,duration_ms,width,height,status,pipeline_version,error_code,created_at,updated_at FROM video_assets WHERE owner=? ORDER BY created_at DESC,id DESC LIMIT 200`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	assets := []VideoAsset{}
	for rows.Next() {
		var asset VideoAsset
		if err = rows.Scan(&asset.ID, &asset.Filename, &asset.MIMEType, &asset.SizeBytes, &asset.SHA256, &asset.ObjectKey, &asset.DurationMS, &asset.Width, &asset.Height, &asset.Status, &asset.PipelineVersion, &asset.ErrorCode, &asset.CreatedAt, &asset.UpdatedAt); err != nil {
			return nil, err
		}
		assets = append(assets, asset)
	}
	return assets, rows.Err()
}

func (s *Store) ClaimVideoJob(ctx context.Context, leaseOwner string, lease time.Duration) (VideoJob, error) {
	if leaseOwner == "" || lease <= 0 {
		return VideoJob{}, errors.New("invalid video job lease")
	}
	now, expires := time.Now().UTC(), time.Now().UTC().Add(lease)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return VideoJob{}, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `UPDATE video_assets SET status='failed',error_code='lease_exhausted',updated_at=? WHERE id IN (SELECT asset_id FROM video_jobs WHERE status='processing' AND lease_expires_at<? AND attempts>=3)`, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err != nil {
		return VideoJob{}, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE video_jobs SET status='failed',lease_owner='',lease_expires_at=NULL,error_code='lease_exhausted',updated_at=? WHERE status='processing' AND lease_expires_at<? AND attempts>=3`, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err != nil {
		return VideoJob{}, err
	}
	query := `SELECT id,asset_id,owner,status,stage,attempts,lease_owner,error_code FROM video_jobs WHERE (status='queued' OR (status='processing' AND lease_expires_at<?)) AND attempts<3 ORDER BY created_at,id LIMIT 1`
	if s.db.dialect == dialectPostgres {
		query += ` FOR UPDATE SKIP LOCKED`
	}
	var job VideoJob
	if err = tx.QueryRowContext(ctx, query, now.Format(time.RFC3339Nano)).Scan(&job.ID, &job.AssetID, &job.Owner, &job.Status, &job.Stage, &job.Attempts, &job.LeaseOwner, &job.ErrorCode); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if commitErr := tx.Commit(); commitErr != nil {
				return VideoJob{}, commitErr
			}
		}
		return VideoJob{}, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE video_jobs SET status='processing',lease_owner=?,lease_expires_at=?,attempts=attempts+1,updated_at=? WHERE id=? AND (status='queued' OR lease_expires_at<?)`, leaseOwner, expires.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), job.ID, now.Format(time.RFC3339Nano))
	if err != nil {
		return VideoJob{}, err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return VideoJob{}, sql.ErrNoRows
	}
	if _, err = tx.ExecContext(ctx, `UPDATE video_assets SET status='processing',error_code='',updated_at=? WHERE id=? AND owner=?`, now.Format(time.RFC3339Nano), job.AssetID, job.Owner); err != nil {
		return VideoJob{}, err
	}
	if err = tx.Commit(); err != nil {
		return VideoJob{}, err
	}
	job.Status, job.LeaseOwner, job.Attempts = "processing", leaseOwner, job.Attempts+1
	return job, nil
}

func (s *Store) CompleteVideoJob(ctx context.Context, job VideoJob, duration int64, width, height int, segments []VideoSegment) error {
	if job.ID == "" || job.AssetID == "" || job.Owner == "" || job.LeaseOwner == "" || duration <= 0 || len(segments) == 0 {
		return errors.New("invalid completed video job")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `DELETE FROM video_segments WHERE asset_id=? AND owner=?`, job.AssetID, job.Owner); err != nil {
		return err
	}
	for index, segment := range segments {
		if segment.StartMS < 0 || segment.EndMS <= segment.StartMS || segment.EndMS > duration || strings.TrimSpace(segment.Summary) == "" || !finiteEmbedding(segment.VisualEmbedding) || !finiteEmbedding(segment.TextEmbedding) || segment.Confidence < 0 || segment.Confidence > 1 {
			return errors.New("invalid video segment")
		}
		labels, _ := json.Marshal(segment.Labels)
		visual, _ := json.Marshal(segment.VisualEmbedding)
		text, _ := json.Marshal(segment.TextEmbedding)
		if _, err = tx.ExecContext(ctx, `INSERT INTO video_segments(id,asset_id,owner,ordinal,start_ms,end_ms,title,summary,transcript,ocr_text,labels_json,visual_embedding_json,text_embedding_json,confidence,semantic_group,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, randomID(), job.AssetID, job.Owner, index, segment.StartMS, segment.EndMS, strings.TrimSpace(segment.Title), strings.TrimSpace(segment.Summary), strings.TrimSpace(segment.Transcript), strings.TrimSpace(segment.OCRText), string(labels), string(visual), string(text), segment.Confidence, strings.TrimSpace(segment.SemanticGroup), now); err != nil {
			return err
		}
	}
	result, err := tx.ExecContext(ctx, `UPDATE video_jobs SET status='completed',stage='completed',lease_owner='',lease_expires_at=NULL,error_code='',updated_at=? WHERE id=? AND asset_id=? AND owner=? AND status='processing' AND lease_owner=?`, now, job.ID, job.AssetID, job.Owner, job.LeaseOwner)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return sql.ErrNoRows
	}
	if _, err = tx.ExecContext(ctx, `UPDATE video_assets SET duration_ms=?,width=?,height=?,status='ready',error_code='',updated_at=? WHERE id=? AND owner=?`, duration, width, height, now, job.AssetID, job.Owner); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) FailVideoJob(ctx context.Context, job VideoJob, code string, retry bool) error {
	status := "failed"
	assetStatus := "failed"
	if retry && job.Attempts < 3 {
		status, assetStatus = "queued", "queued"
	}
	code = strings.TrimSpace(code)
	if len(code) > 80 {
		code = code[:80]
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE video_jobs SET status=?,lease_owner='',lease_expires_at=NULL,error_code=?,updated_at=? WHERE id=? AND owner=? AND lease_owner=?`, status, code, now, job.ID, job.Owner, job.LeaseOwner)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return sql.ErrNoRows
	}
	if _, err = tx.ExecContext(ctx, `UPDATE video_assets SET status=?,error_code=?,updated_at=? WHERE id=? AND owner=?`, assetStatus, code, now, job.AssetID, job.Owner); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) VideoSegments(ctx context.Context, owner, assetID string) ([]VideoSegment, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,asset_id,ordinal,start_ms,end_ms,title,summary,transcript,ocr_text,labels_json,visual_embedding_json,text_embedding_json,confidence,semantic_group FROM video_segments WHERE owner=? AND asset_id=? ORDER BY ordinal`, owner, assetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanVideoSegments(rows)
}

func (s *Store) SearchVideoSegments(ctx context.Context, owner, query string, queryEmbedding []float64, limit int) ([]VideoSearchResult, error) {
	if limit < 1 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `SELECT s.id,s.asset_id,s.ordinal,s.start_ms,s.end_ms,s.title,s.summary,s.transcript,s.ocr_text,s.labels_json,s.visual_embedding_json,s.text_embedding_json,s.confidence,s.semantic_group,a.filename FROM video_segments s JOIN video_assets a ON a.id=s.asset_id WHERE s.owner=? AND a.status='ready' ORDER BY a.created_at DESC,s.ordinal LIMIT 5000`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	terms := normalizedTerms(query)
	results := []VideoSearchResult{}
	for rows.Next() {
		var result VideoSearchResult
		var labels, visual, text string
		if err = rows.Scan(&result.ID, &result.AssetID, &result.Ordinal, &result.StartMS, &result.EndMS, &result.Title, &result.Summary, &result.Transcript, &result.OCRText, &labels, &visual, &text, &result.Confidence, &result.SemanticGroup, &result.Filename); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(labels), &result.Labels)
		_ = json.Unmarshal([]byte(visual), &result.VisualEmbedding)
		_ = json.Unmarshal([]byte(text), &result.TextEmbedding)
		haystack := strings.ToLower(strings.Join([]string{result.Title, result.Summary, result.Transcript, result.OCRText, strings.Join(result.Labels, " ")}, " "))
		keyword := 0.0
		for _, term := range terms {
			if strings.Contains(haystack, term) {
				keyword += 1
			}
		}
		if len(terms) > 0 {
			keyword /= float64(len(terms))
		}
		// Both vectors come from the same Ark multimodal space. A text query may
		// therefore match either the generated description or the actual frame.
		semantic := max(cosine(queryEmbedding, result.TextEmbedding), cosine(queryEmbedding, result.VisualEmbedding))
		result.Score = 0.55*keyword + 0.45*max(semantic, 0)
		if result.Score > 0 || len(terms) == 0 {
			results = append(results, result)
		}
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].Score > results[j].Score })
	if len(results) > limit {
		results = results[:limit]
	}
	return results, rows.Err()
}

func scanVideoSegments(rows *sql.Rows) ([]VideoSegment, error) {
	segments := []VideoSegment{}
	for rows.Next() {
		var segment VideoSegment
		var labels, visual, text string
		if err := rows.Scan(&segment.ID, &segment.AssetID, &segment.Ordinal, &segment.StartMS, &segment.EndMS, &segment.Title, &segment.Summary, &segment.Transcript, &segment.OCRText, &labels, &visual, &text, &segment.Confidence, &segment.SemanticGroup); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(labels), &segment.Labels)
		_ = json.Unmarshal([]byte(visual), &segment.VisualEmbedding)
		_ = json.Unmarshal([]byte(text), &segment.TextEmbedding)
		segments = append(segments, segment)
	}
	return segments, rows.Err()
}

func finiteEmbedding(values []float64) bool {
	if len(values) == 0 || len(values) > 4096 {
		return false
	}
	for _, value := range values {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return false
		}
	}
	return true
}

func normalizedTerms(value string) []string {
	return strings.Fields(strings.ToLower(strings.TrimSpace(value)))
}

func cosine(left, right []float64) float64 {
	if len(left) == 0 || len(left) != len(right) {
		return 0
	}
	var dot, a, b float64
	for index := range left {
		dot += left[index] * right[index]
		a += left[index] * left[index]
		b += right[index] * right[index]
	}
	if a == 0 || b == 0 {
		return 0
	}
	return dot / math.Sqrt(a*b)
}
