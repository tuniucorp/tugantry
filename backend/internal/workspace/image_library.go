package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"
)

const ImagePipelineVersion = "image-semantic-v1-volc-ark"

type ImageAsset struct {
	ID, Filename, MIMEType, SHA256, ObjectKey, Status, PipelineVersion, ErrorCode, CreatedAt, UpdatedAt string
	SizeBytes                                                                                           int64
	Width, Height                                                                                       int
	Title, Summary, OCRText, SemanticGroup                                                              string
	Labels                                                                                              []string
	VisualEmbedding, TextEmbedding                                                                      []float64
	Confidence                                                                                          float64
}

type ImageJob struct {
	ID, AssetID, Owner, Status, Stage, LeaseOwner, ErrorCode string
	Attempts                                                 int
}

type ImageSearchResult struct {
	ImageAsset
	Score float64 `json:"score"`
}

func (s *Store) CreateImageAsset(ctx context.Context, owner, filename, mimeType string, size int64, digest, objectKey string) (ImageAsset, bool, error) {
	owner, filename, mimeType, digest, objectKey = strings.TrimSpace(owner), strings.TrimSpace(filename), strings.TrimSpace(mimeType), strings.ToLower(strings.TrimSpace(digest)), strings.TrimSpace(objectKey)
	if owner == "" || filename == "" || len(filename) > 240 || mimeType == "" || size <= 0 || len(digest) != 64 || objectKey == "" {
		return ImageAsset{}, false, errors.New("invalid image asset")
	}
	if existing, err := s.imageAssetByDigest(ctx, owner, digest); err == nil {
		return existing, false, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return ImageAsset{}, false, err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	asset := ImageAsset{ID: randomID(), Filename: filename, MIMEType: mimeType, SizeBytes: size, SHA256: digest, ObjectKey: objectKey, Status: "queued", PipelineVersion: ImagePipelineVersion, CreatedAt: now, UpdatedAt: now}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ImageAsset{}, false, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO image_assets(id,owner,filename,mime_type,size_bytes,sha256,object_key,status,pipeline_version,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, asset.ID, owner, filename, mimeType, size, digest, objectKey, asset.Status, asset.PipelineVersion, now, now); err != nil {
		return ImageAsset{}, false, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO image_jobs(id,asset_id,owner,status,stage,created_at,updated_at) VALUES(?,?,?,?,?,?,?)`, randomID(), asset.ID, owner, "queued", "analyze", now, now); err != nil {
		return ImageAsset{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return ImageAsset{}, false, err
	}
	return asset, true, nil
}

func (s *Store) imageAssetByDigest(ctx context.Context, owner, digest string) (ImageAsset, error) {
	return s.scanImageAsset(s.db.QueryRowContext(ctx, imageAssetSelect+` WHERE owner=? AND sha256=? AND pipeline_version=?`, owner, digest, ImagePipelineVersion))
}

const imageAssetSelect = `SELECT id,filename,mime_type,size_bytes,sha256,object_key,width,height,title,summary,ocr_text,labels_json,visual_embedding_json,text_embedding_json,confidence,semantic_group,status,pipeline_version,error_code,created_at,updated_at FROM image_assets`

func (s *Store) ImageAsset(ctx context.Context, owner, id string) (ImageAsset, error) {
	return s.scanImageAsset(s.db.QueryRowContext(ctx, imageAssetSelect+` WHERE owner=? AND id=?`, owner, id))
}

func (s *Store) scanImageAsset(row *sql.Row) (ImageAsset, error) {
	var asset ImageAsset
	var labels, visual, text string
	err := row.Scan(&asset.ID, &asset.Filename, &asset.MIMEType, &asset.SizeBytes, &asset.SHA256, &asset.ObjectKey, &asset.Width, &asset.Height, &asset.Title, &asset.Summary, &asset.OCRText, &labels, &visual, &text, &asset.Confidence, &asset.SemanticGroup, &asset.Status, &asset.PipelineVersion, &asset.ErrorCode, &asset.CreatedAt, &asset.UpdatedAt)
	_ = json.Unmarshal([]byte(labels), &asset.Labels)
	_ = json.Unmarshal([]byte(visual), &asset.VisualEmbedding)
	_ = json.Unmarshal([]byte(text), &asset.TextEmbedding)
	return asset, err
}

func (s *Store) ListImageAssets(ctx context.Context, owner string) ([]ImageAsset, error) {
	rows, err := s.db.QueryContext(ctx, imageAssetSelect+` WHERE owner=? ORDER BY created_at DESC,id DESC LIMIT 200`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ImageAsset{}
	for rows.Next() {
		var asset ImageAsset
		var labels, visual, text string
		if err = rows.Scan(&asset.ID, &asset.Filename, &asset.MIMEType, &asset.SizeBytes, &asset.SHA256, &asset.ObjectKey, &asset.Width, &asset.Height, &asset.Title, &asset.Summary, &asset.OCRText, &labels, &visual, &text, &asset.Confidence, &asset.SemanticGroup, &asset.Status, &asset.PipelineVersion, &asset.ErrorCode, &asset.CreatedAt, &asset.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(labels), &asset.Labels)
		_ = json.Unmarshal([]byte(visual), &asset.VisualEmbedding)
		_ = json.Unmarshal([]byte(text), &asset.TextEmbedding)
		result = append(result, asset)
	}
	return result, rows.Err()
}

func (s *Store) ClaimImageJob(ctx context.Context, leaseOwner string, lease time.Duration) (ImageJob, error) {
	if leaseOwner == "" || lease <= 0 {
		return ImageJob{}, errors.New("invalid image job lease")
	}
	now, expires := time.Now().UTC(), time.Now().UTC().Add(lease)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ImageJob{}, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `UPDATE image_assets SET status='failed',error_code='lease_exhausted',updated_at=? WHERE id IN (SELECT asset_id FROM image_jobs WHERE status='processing' AND lease_expires_at<? AND attempts>=3)`, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err != nil {
		return ImageJob{}, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE image_jobs SET status='failed',lease_owner='',lease_expires_at=NULL,error_code='lease_exhausted',updated_at=? WHERE status='processing' AND lease_expires_at<? AND attempts>=3`, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err != nil {
		return ImageJob{}, err
	}
	query := `SELECT id,asset_id,owner,status,stage,attempts,lease_owner,error_code FROM image_jobs WHERE (status='queued' OR (status='processing' AND lease_expires_at<?)) AND attempts<3 ORDER BY created_at,id LIMIT 1`
	if s.db.dialect == dialectPostgres {
		query += ` FOR UPDATE SKIP LOCKED`
	}
	var job ImageJob
	if err = tx.QueryRowContext(ctx, query, now.Format(time.RFC3339Nano)).Scan(&job.ID, &job.AssetID, &job.Owner, &job.Status, &job.Stage, &job.Attempts, &job.LeaseOwner, &job.ErrorCode); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if commitErr := tx.Commit(); commitErr != nil {
				return ImageJob{}, commitErr
			}
		}
		return ImageJob{}, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE image_jobs SET status='processing',lease_owner=?,lease_expires_at=?,attempts=attempts+1,updated_at=? WHERE id=? AND (status='queued' OR lease_expires_at<?)`, leaseOwner, expires.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), job.ID, now.Format(time.RFC3339Nano))
	if err != nil {
		return ImageJob{}, err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return ImageJob{}, sql.ErrNoRows
	}
	if _, err = tx.ExecContext(ctx, `UPDATE image_assets SET status='processing',error_code='',updated_at=? WHERE id=? AND owner=?`, now.Format(time.RFC3339Nano), job.AssetID, job.Owner); err != nil {
		return ImageJob{}, err
	}
	if err = tx.Commit(); err != nil {
		return ImageJob{}, err
	}
	job.Status, job.LeaseOwner, job.Attempts = "processing", leaseOwner, job.Attempts+1
	return job, nil
}

func (s *Store) CompleteImageJob(ctx context.Context, job ImageJob, width, height int, title, summary, ocrText string, labels []string, visual, text []float64, confidence float64, semanticGroup string) error {
	if job.ID == "" || job.AssetID == "" || job.Owner == "" || job.LeaseOwner == "" || width < 1 || height < 1 || strings.TrimSpace(summary) == "" || len(labels) > 8 || !finiteEmbedding(visual) || !finiteEmbedding(text) || confidence < 0 || confidence > 1 {
		return errors.New("invalid completed image job")
	}
	labelsJSON, _ := json.Marshal(labels)
	visualJSON, _ := json.Marshal(visual)
	textJSON, _ := json.Marshal(text)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE image_jobs SET status='completed',stage='completed',lease_owner='',lease_expires_at=NULL,error_code='',updated_at=? WHERE id=? AND asset_id=? AND owner=? AND status='processing' AND lease_owner=?`, now, job.ID, job.AssetID, job.Owner, job.LeaseOwner)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return sql.ErrNoRows
	}
	_, err = tx.ExecContext(ctx, `UPDATE image_assets SET width=?,height=?,title=?,summary=?,ocr_text=?,labels_json=?,visual_embedding_json=?,text_embedding_json=?,confidence=?,semantic_group=?,status='ready',error_code='',updated_at=? WHERE id=? AND owner=?`, width, height, strings.TrimSpace(title), strings.TrimSpace(summary), strings.TrimSpace(ocrText), string(labelsJSON), string(visualJSON), string(textJSON), confidence, strings.TrimSpace(semanticGroup), now, job.AssetID, job.Owner)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) FailImageJob(ctx context.Context, job ImageJob, code string, retry bool) error {
	status, assetStatus := "failed", "failed"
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
	result, err := tx.ExecContext(ctx, `UPDATE image_jobs SET status=?,lease_owner='',lease_expires_at=NULL,error_code=?,updated_at=? WHERE id=? AND owner=? AND lease_owner=?`, status, code, now, job.ID, job.Owner, job.LeaseOwner)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return sql.ErrNoRows
	}
	if _, err = tx.ExecContext(ctx, `UPDATE image_assets SET status=?,error_code=?,updated_at=? WHERE id=? AND owner=?`, assetStatus, code, now, job.AssetID, job.Owner); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SearchImages(ctx context.Context, owner, query string, embedding []float64, limit int) ([]ImageSearchResult, error) {
	if limit < 1 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, imageAssetSelect+` WHERE owner=? AND status='ready' ORDER BY created_at DESC,id DESC LIMIT 5000`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	terms := normalizedTerms(query)
	results := []ImageSearchResult{}
	for rows.Next() {
		var asset ImageAsset
		var labels, visual, text string
		if err = rows.Scan(&asset.ID, &asset.Filename, &asset.MIMEType, &asset.SizeBytes, &asset.SHA256, &asset.ObjectKey, &asset.Width, &asset.Height, &asset.Title, &asset.Summary, &asset.OCRText, &labels, &visual, &text, &asset.Confidence, &asset.SemanticGroup, &asset.Status, &asset.PipelineVersion, &asset.ErrorCode, &asset.CreatedAt, &asset.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(labels), &asset.Labels)
		_ = json.Unmarshal([]byte(visual), &asset.VisualEmbedding)
		_ = json.Unmarshal([]byte(text), &asset.TextEmbedding)
		haystack := strings.ToLower(strings.Join([]string{asset.Title, asset.Summary, asset.OCRText, strings.Join(asset.Labels, " ")}, " "))
		keyword := 0.0
		for _, term := range terms {
			if strings.Contains(haystack, term) {
				keyword++
			}
		}
		if len(terms) > 0 {
			keyword /= float64(len(terms))
		}
		semantic := max(cosine(embedding, asset.TextEmbedding), cosine(embedding, asset.VisualEmbedding))
		score := .55*keyword + .45*max(semantic, 0)
		if score > 0 {
			results = append(results, ImageSearchResult{ImageAsset: asset, Score: score})
		}
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].Score > results[j].Score })
	if len(results) > limit {
		results = results[:limit]
	}
	return results, rows.Err()
}
