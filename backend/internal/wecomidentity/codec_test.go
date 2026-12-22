package wecomidentity

import (
	"testing"
)

func TestCodecEncryptsAndBuildsScopedBlindIndex(t *testing.T) {
	codec, err := New("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	first, err := codec.Encrypt("employee-user-id")
	if err != nil {
		t.Fatal(err)
	}
	second, _ := codec.Encrypt("employee-user-id")
	if first == second || first == "employee-user-id" {
		t.Fatal("ciphertexts must be randomized and opaque")
	}
	plain, err := codec.Decrypt(first)
	if err != nil || plain != "employee-user-id" {
		t.Fatalf("decrypt=%q err=%v", plain, err)
	}
	if codec.Lookup("corp-a", "employee-user-id") == codec.Lookup("corp-b", "employee-user-id") {
		t.Fatal("blind index must be scoped to the enterprise")
	}
	if codec.PairingCodeHash("ABCDEFGHJK") != codec.PairingCodeHash("ABCDEFGHJK") || codec.PairingCodeHash("ABCDEFGHJK") == codec.PairingCodeHash("ABCDEFGHJL") {
		t.Fatal("pairing code hashes must be deterministic and distinct")
	}
	chatCiphertext, err := codec.EncryptChatID("single-chat-session")
	if err != nil {
		t.Fatal(err)
	}
	chatID, err := codec.DecryptChatID(chatCiphertext)
	if err != nil || chatID != "single-chat-session" {
		t.Fatalf("decrypt chat=%q err=%v", chatID, err)
	}
	if _, err = codec.Decrypt(chatCiphertext); err == nil {
		t.Fatal("chat ciphertext must not decrypt in the user ID domain")
	}
	if _, err = codec.DecryptChatID(first); err == nil {
		t.Fatal("user ID ciphertext must not decrypt in the chat ID domain")
	}
}
