package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const systemLLMSettingsID = "default"

// SecretCodec encrypts and decrypts platform-stored LLM credentials.
type SecretCodec interface {
	Encrypt(plaintext string) (string, error)
	Decrypt(ciphertext string) (string, error)
}

// SystemLLMConfig stores the platform-level LLM provider, model, and encrypted API key.
type SystemLLMConfig struct {
	Provider   string   `json:"provider"`
	BaseURL    string   `json:"baseUrl"`
	ModelID    string   `json:"modelId"`
	Models     []string `json:"models"`
	APIKey     string   `json:"-"`
	APIKeyHint string   `json:"maskedApiKey,omitempty"`
	UpdatedBy  string   `json:"updatedBy,omitempty"`
	UpdatedAt  string   `json:"updatedAt,omitempty"`
}

// MaskAPIKey renders a non-reversible hint for an API key.
func MaskAPIKey(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) <= 8 {
		return strings.Repeat("*", len(trimmed))
	}
	return trimmed[:4] + "..." + trimmed[len(trimmed)-4:]
}

func normalizeModelList(models []string, primary string) []string {
	seen := make(map[string]bool, len(models)+1)
	out := make([]string, 0, len(models)+1)
	appendUnique := func(id string) {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" || seen[trimmed] {
			return
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	appendUnique(primary)
	for _, id := range models {
		appendUnique(id)
	}
	return out
}

// SystemLLMConfig returns the saved platform LLM configuration, if any.
func (s *Store) SystemLLMConfig(ctx context.Context, codec SecretCodec) (SystemLLMConfig, bool, error) {
	var cfg SystemLLMConfig
	var modelsJSON string
	var ciphertext string
	err := s.db.QueryRowContext(
		ctx,
		`SELECT provider, base_url, model_id, models_json, api_key_ciphertext, api_key_hint, updated_by, updated_at
		 FROM system_llm_settings
		 WHERE id=?`,
		systemLLMSettingsID,
	).Scan(
		&cfg.Provider,
		&cfg.BaseURL,
		&cfg.ModelID,
		&modelsJSON,
		&ciphertext,
		&cfg.APIKeyHint,
		&cfg.UpdatedBy,
		&cfg.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return SystemLLMConfig{}, false, nil
	}
	if err != nil {
		return SystemLLMConfig{}, false, err
	}
	if strings.TrimSpace(modelsJSON) != "" {
		if err := json.Unmarshal([]byte(modelsJSON), &cfg.Models); err != nil {
			return SystemLLMConfig{}, false, err
		}
	}
	cfg.Models = normalizeModelList(cfg.Models, cfg.ModelID)
	if ciphertext != "" {
		if codec == nil {
			return SystemLLMConfig{}, false, errors.New("secret codec required")
		}
		plaintext, err := codec.Decrypt(ciphertext)
		if err != nil {
			return SystemLLMConfig{}, false, err
		}
		cfg.APIKey = plaintext
		if cfg.APIKeyHint == "" {
			cfg.APIKeyHint = MaskAPIKey(plaintext)
		}
	}
	return cfg, true, nil
}

// SaveSystemLLMConfig persists the encrypted platform LLM configuration.
func (s *Store) SaveSystemLLMConfig(ctx context.Context, codec SecretCodec, cfg SystemLLMConfig) (SystemLLMConfig, error) {
	cfg.Provider = strings.ToLower(strings.TrimSpace(cfg.Provider))
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	cfg.ModelID = strings.TrimSpace(cfg.ModelID)
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	cfg.UpdatedBy = strings.TrimSpace(cfg.UpdatedBy)
	if cfg.Provider == "" {
		return SystemLLMConfig{}, errors.New("provider is required")
	}
	if cfg.ModelID == "" {
		return SystemLLMConfig{}, errors.New("modelId is required")
	}
	if codec == nil {
		return SystemLLMConfig{}, errors.New("secret codec required")
	}
	cfg.Models = normalizeModelList(cfg.Models, cfg.ModelID)

	var ciphertext string
	if cfg.APIKey != "" {
		var err error
		ciphertext, err = codec.Encrypt(cfg.APIKey)
		if err != nil {
			return SystemLLMConfig{}, err
		}
		cfg.APIKeyHint = MaskAPIKey(cfg.APIKey)
	} else {
		var existingHint string
		err := s.db.QueryRowContext(
			ctx,
			`SELECT api_key_ciphertext, api_key_hint FROM system_llm_settings WHERE id=?`,
			systemLLMSettingsID,
		).Scan(&ciphertext, &existingHint)
		if errors.Is(err, sql.ErrNoRows) || ciphertext == "" {
			return SystemLLMConfig{}, errors.New("apiKey is required")
		}
		if err != nil {
			return SystemLLMConfig{}, err
		}
		plaintext, err := codec.Decrypt(ciphertext)
		if err != nil {
			return SystemLLMConfig{}, err
		}
		cfg.APIKey = plaintext
		if existingHint != "" {
			cfg.APIKeyHint = existingHint
		} else {
			cfg.APIKeyHint = MaskAPIKey(plaintext)
		}
	}

	modelsBytes, err := json.Marshal(cfg.Models)
	if err != nil {
		return SystemLLMConfig{}, err
	}
	cfg.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	_, err = s.db.ExecContext(
		ctx,
		`INSERT INTO system_llm_settings(id, provider, base_url, model_id, models_json, api_key_ciphertext, api_key_hint, updated_by, updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET
			provider=excluded.provider,
			base_url=excluded.base_url,
			model_id=excluded.model_id,
			models_json=excluded.models_json,
			api_key_ciphertext=excluded.api_key_ciphertext,
			api_key_hint=excluded.api_key_hint,
			updated_by=excluded.updated_by,
			updated_at=excluded.updated_at`,
		systemLLMSettingsID,
		cfg.Provider,
		cfg.BaseURL,
		cfg.ModelID,
		string(modelsBytes),
		ciphertext,
		cfg.APIKeyHint,
		cfg.UpdatedBy,
		cfg.UpdatedAt,
	)
	if err != nil {
		return SystemLLMConfig{}, err
	}
	return cfg, nil
}
