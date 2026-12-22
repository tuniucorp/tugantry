package wecomidentity

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
)

// Codec keeps enterprise WeCom identifiers opaque at rest while retaining a
// deterministic blind index for inbound AIBot message routing.
type Codec struct {
	aead      cipher.AEAD
	lookupKey [32]byte
	channel   string
}

func New(secret string) (*Codec, error) {
	return NewForChannel(secret, "wecom")
}

// NewForChannel creates an isolated identity codec for a trusted chat channel.
// Keeping the channel in every KDF/AAD domain prevents identifiers or pairing
// codes from one provider from being replayed against another provider.
func NewForChannel(secret, channel string) (*Codec, error) {
	if len(secret) < 32 {
		return nil, errors.New("chat identity encryption requires a strong session secret")
	}
	if channel == "" {
		return nil, errors.New("chat identity channel is required")
	}
	encryptionKey := sha256.Sum256([]byte("tugantry/" + channel + "-identity/encryption/v1\x00" + secret))
	lookupKey := sha256.Sum256([]byte("tugantry/" + channel + "-identity/lookup/v1\x00" + secret))
	block, err := aes.NewCipher(encryptionKey[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Codec{aead: aead, lookupKey: lookupKey, channel: channel}, nil
}

func (c *Codec) Lookup(corpID, userID string) string {
	mac := hmac.New(sha256.New, c.lookupKey[:])
	_, _ = mac.Write([]byte(corpID))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(userID))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// PairingCodeHash keeps short-lived pairing secrets out of persistent storage.
func (c *Codec) PairingCodeHash(code string) string {
	mac := hmac.New(sha256.New, c.lookupKey[:])
	_, _ = mac.Write([]byte(c.channel + "-pairing-code/v1"))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(code))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (c *Codec) Encrypt(userID string) (string, error) {
	return c.encrypt(userID, c.channel+"-user-id/v1")
}

func (c *Codec) EncryptChatID(chatID string) (string, error) {
	return c.encrypt(chatID, c.channel+"-chat-id/v1")
}

func (c *Codec) encrypt(value, domain string) (string, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := c.aead.Seal(nil, nonce, []byte(value), []byte(domain))
	return base64.RawURLEncoding.EncodeToString(append(nonce, sealed...)), nil
}

func (c *Codec) Decrypt(encoded string) (string, error) {
	return c.decrypt(encoded, c.channel+"-user-id/v1")
}

func (c *Codec) DecryptChatID(encoded string) (string, error) {
	return c.decrypt(encoded, c.channel+"-chat-id/v1")
}

func (c *Codec) decrypt(encoded, domain string) (string, error) {
	value, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(value) <= c.aead.NonceSize() {
		return "", errors.New("invalid encrypted WeCom identity")
	}
	plain, err := c.aead.Open(nil, value[:c.aead.NonceSize()], value[c.aead.NonceSize():], []byte(domain))
	if err != nil {
		return "", errors.New("invalid encrypted WeCom identity")
	}
	return string(plain), nil
}
