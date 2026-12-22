package workspace

import (
	"context"
	"encoding/base64"
	"testing"
)

type stubCodec struct{}

func (stubCodec) Encrypt(plaintext string) (string, error) {
	return "enc:" + base64.StdEncoding.EncodeToString([]byte(plaintext)), nil
}

func (stubCodec) Decrypt(ciphertext string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(ciphertext[len("enc:"):])
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func TestSystemLLMConfigLifecycle(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	codec := stubCodec{}

	if _, found, err := store.SystemLLMConfig(ctx, codec); err != nil || found {
		t.Fatalf("expected empty system llm config, found=%v err=%v", found, err)
	}

	if _, err := store.SaveSystemLLMConfig(ctx, codec, SystemLLMConfig{
		Provider: "deepseek",
		BaseURL:  "https://api.deepseek.com/v1/",
		ModelID:  "deepseek-chat",
	}); err == nil {
		t.Fatal("expected error when saving initial config without apiKey")
	}

	saved, err := store.SaveSystemLLMConfig(ctx, codec, SystemLLMConfig{
		Provider:  "deepseek",
		BaseURL:   "https://api.deepseek.com/v1/",
		ModelID:   "deepseek-chat",
		Models:    []string{"deepseek-reasoner"},
		APIKey:    "sk-test-1234567890abcd",
		UpdatedBy: "admin",
	})
	if err != nil {
		t.Fatalf("save system llm config: %v", err)
	}
	if saved.BaseURL != "https://api.deepseek.com/v1" {
		t.Fatalf("expected trimmed baseURL, got %q", saved.BaseURL)
	}
	if saved.APIKeyHint != "sk-t...abcd" {
		t.Fatalf("unexpected masked hint %q", saved.APIKeyHint)
	}
	if len(saved.Models) != 2 || saved.Models[0] != "deepseek-chat" || saved.Models[1] != "deepseek-reasoner" {
		t.Fatalf("unexpected models list: %#v", saved.Models)
	}

	// Verify ciphertext is stored rather than raw key.
	var storedCipher string
	if err := store.db.QueryRow(`SELECT api_key_ciphertext FROM system_llm_settings WHERE id=?`, systemLLMSettingsID).Scan(&storedCipher); err != nil {
		t.Fatalf("query raw ciphertext: %v", err)
	}
	if storedCipher == saved.APIKey || storedCipher == "" {
		t.Fatalf("expected encrypted api_key_ciphertext, got %q", storedCipher)
	}

	loaded, found, err := store.SystemLLMConfig(ctx, codec)
	if err != nil || !found {
		t.Fatalf("load saved system llm config: found=%v err=%v", found, err)
	}
	if loaded.APIKey != "sk-test-1234567890abcd" || loaded.ModelID != "deepseek-chat" {
		t.Fatalf("unexpected loaded config: %#v", loaded)
	}

	// Updating modelId without re-entering API key preserves existing encrypted key.
	updated, err := store.SaveSystemLLMConfig(ctx, codec, SystemLLMConfig{
		Provider:  "deepseek",
		BaseURL:   "https://api.deepseek.com/v1",
		ModelID:   "deepseek-reasoner",
		Models:    []string{"deepseek-chat", "deepseek-reasoner"},
		UpdatedBy: "admin",
	})
	if err != nil {
		t.Fatalf("update system llm config without new key: %v", err)
	}
	if updated.APIKey != "sk-test-1234567890abcd" || updated.ModelID != "deepseek-reasoner" {
		t.Fatalf("expected preserved API key and updated modelId, got %#v", updated)
	}
}
