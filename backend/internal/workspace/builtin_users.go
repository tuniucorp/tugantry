package workspace

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/scrypt"
)

var (
	ErrBuiltinUserExists   = errors.New("builtin user already exists")
	ErrBuiltinUserNotFound = errors.New("builtin user not found")
	ErrInvalidCredentials  = errors.New("invalid username or password")
	ErrBuiltinUserDisabled = errors.New("user account is disabled")
	ErrLastAdmin           = errors.New("cannot remove or demote the last enabled administrator")
	ErrAlreadyInitialized  = errors.New("builtin authentication already initialized")
)

var builtinUsernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// BuiltinUser represents a locally managed user account stored in SQL when AUTH_MODE=builtin.
type BuiltinUser struct {
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Email       string `json:"email"`
	Role        string `json:"role"`
	Disabled    bool   `json:"disabled"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
}

// BuiltinUserUpdate updates mutable fields of an existing local user.
type BuiltinUserUpdate struct {
	DisplayName *string `json:"displayName,omitempty"`
	Email       *string `json:"email,omitempty"`
	Role        *string `json:"role,omitempty"`
	Disabled    *bool   `json:"disabled,omitempty"`
	Password    *string `json:"password,omitempty"`
}

func NormalizeBuiltinUsername(username string) string {
	return strings.ToLower(strings.TrimSpace(username))
}

func ValidBuiltinUsername(username string) bool {
	return builtinUsernamePattern.MatchString(username)
}

func ValidBuiltinPassword(password string) bool {
	return len(password) >= 8 && len(password) <= 256 && !strings.ContainsRune(password, '\x00')
}

const (
	scryptN      = 32768
	scryptR      = 8
	scryptP      = 1
	scryptKeyLen = 32
)

func hashPassword(password string) (string, error) {
	if !ValidBuiltinPassword(password) {
		return "", errors.New("password must be between 8 and 256 characters")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	dk, err := scrypt.Key([]byte(password), salt, scryptN, scryptR, scryptP, scryptKeyLen)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("scrypt$%d$%d$%d$%s$%s",
		scryptN, scryptR, scryptP,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(dk),
	), nil
}

func verifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "scrypt" {
		return false
	}
	n, errN := strconv.Atoi(parts[1])
	r, errR := strconv.Atoi(parts[2])
	p, errP := strconv.Atoi(parts[3])
	salt, errS := base64.RawStdEncoding.DecodeString(parts[4])
	want, errK := base64.RawStdEncoding.DecodeString(parts[5])
	if errN != nil || errR != nil || errP != nil || errS != nil || errK != nil || n < 1024 || r < 1 || p < 1 || len(salt) < 8 || len(want) != scryptKeyLen {
		return false
	}
	got, err := scrypt.Key([]byte(password), salt, n, r, p, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

// HasBuiltinUsers reports whether at least one local user exists.
func (s *Store) HasBuiltinUsers(ctx context.Context) (bool, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM builtin_users`).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

// EnsureBuiltinAdmin idempotently creates the configured bootstrap administrator
// when that username does not yet exist. Existing users (including updated passwords)
// are left untouched.
func (s *Store) EnsureBuiltinAdmin(ctx context.Context, username, password, displayName, email string) error {
	username = NormalizeBuiltinUsername(username)
	if !ValidBuiltinUsername(username) {
		return errors.New("invalid admin username")
	}
	if !ValidBuiltinPassword(password) {
		return errors.New("admin password must be at least 8 characters")
	}
	var existing string
	err := s.db.QueryRowContext(ctx, `SELECT username FROM builtin_users WHERE username=?`, username).Scan(&existing)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = s.CreateBuiltinUser(ctx, username, password, displayName, email, "admin")
	if errors.Is(err, ErrBuiltinUserExists) {
		return nil
	}
	return err
}

// SetupFirstAdmin atomically initializes the first administrator when no users exist yet.
func (s *Store) SetupFirstAdmin(ctx context.Context, username, password, displayName, email string) (BuiltinUser, error) {
	username = NormalizeBuiltinUsername(username)
	if !ValidBuiltinUsername(username) {
		return BuiltinUser{}, errors.New("invalid username")
	}
	hash, err := hashPassword(password)
	if err != nil {
		return BuiltinUser{}, err
	}
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = username
	}
	email = strings.TrimSpace(email)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return BuiltinUser{}, err
	}
	defer tx.Rollback()
	var count int
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM builtin_users`).Scan(&count); err != nil {
		return BuiltinUser{}, err
	}
	if count > 0 {
		return BuiltinUser{}, ErrAlreadyInitialized
	}
	if _, err = tx.ExecContext(ctx,
		`INSERT INTO builtin_users(username,display_name,email,role,password_hash,disabled,created_at,updated_at) VALUES(?,?,?,?,?,0,?,?)`,
		username, displayName, email, "admin", hash, now, now,
	); err != nil {
		return BuiltinUser{}, err
	}
	if err = tx.Commit(); err != nil {
		return BuiltinUser{}, err
	}
	return BuiltinUser{
		Username: username, DisplayName: displayName, Email: email, Role: "admin",
		Disabled: false, CreatedAt: now, UpdatedAt: now,
	}, nil
}

// CreateBuiltinUser inserts a new local user with a salted scrypt password hash.
func (s *Store) CreateBuiltinUser(ctx context.Context, username, password, displayName, email, role string) (BuiltinUser, error) {
	username = NormalizeBuiltinUsername(username)
	if !ValidBuiltinUsername(username) {
		return BuiltinUser{}, errors.New("invalid username")
	}
	if role != "admin" && role != "member" {
		return BuiltinUser{}, errors.New("invalid role")
	}
	hash, err := hashPassword(password)
	if err != nil {
		return BuiltinUser{}, err
	}
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = username
	}
	email = strings.TrimSpace(email)
	if len([]rune(displayName)) > 128 || len(email) > 254 {
		return BuiltinUser{}, errors.New("invalid user profile fields")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO builtin_users(username,display_name,email,role,password_hash,disabled,created_at,updated_at) VALUES(?,?,?,?,?,0,?,?) ON CONFLICT(username) DO NOTHING`,
		username, displayName, email, role, hash, now, now,
	)
	if err != nil {
		return BuiltinUser{}, err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return BuiltinUser{}, ErrBuiltinUserExists
	}
	return BuiltinUser{
		Username: username, DisplayName: displayName, Email: email, Role: role,
		Disabled: false, CreatedAt: now, UpdatedAt: now,
	}, nil
}

// AuthenticateBuiltinUser verifies credentials against builtin_users in constant time.
func (s *Store) AuthenticateBuiltinUser(ctx context.Context, username, password string) (BuiltinUser, error) {
	username = NormalizeBuiltinUsername(username)
	if !ValidBuiltinUsername(username) || password == "" {
		return BuiltinUser{}, ErrInvalidCredentials
	}
	var user BuiltinUser
	var hash string
	var disabledInt int
	err := s.db.QueryRowContext(ctx,
		`SELECT username,display_name,email,role,password_hash,disabled,created_at,updated_at FROM builtin_users WHERE username=?`,
		username,
	).Scan(&user.Username, &user.DisplayName, &user.Email, &user.Role, &hash, &disabledInt, &user.CreatedAt, &user.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		// Burn scrypt work even on unknown usernames to prevent timing side-channels.
		_ = verifyPassword("scrypt$32768$8$1$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", password)
		return BuiltinUser{}, ErrInvalidCredentials
	}
	if err != nil {
		return BuiltinUser{}, err
	}
	user.Disabled = disabledInt != 0
	if !verifyPassword(hash, password) {
		return BuiltinUser{}, ErrInvalidCredentials
	}
	if user.Disabled {
		return BuiltinUser{}, ErrBuiltinUserDisabled
	}
	return user, nil
}

// ListBuiltinUsers returns all locally managed users ordered by creation time.
func (s *Store) ListBuiltinUsers(ctx context.Context) ([]BuiltinUser, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT username,display_name,email,role,disabled,created_at,updated_at FROM builtin_users ORDER BY created_at ASC, username ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := []BuiltinUser{}
	for rows.Next() {
		var u BuiltinUser
		var disabledInt int
		if err := rows.Scan(&u.Username, &u.DisplayName, &u.Email, &u.Role, &disabledInt, &u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, err
		}
		u.Disabled = disabledInt != 0
		users = append(users, u)
	}
	return users, rows.Err()
}

// UpdateBuiltinUser modifies profile, role, disabled state, or password.
func (s *Store) UpdateBuiltinUser(ctx context.Context, username string, patch BuiltinUserUpdate) (BuiltinUser, error) {
	username = NormalizeBuiltinUsername(username)
	if !ValidBuiltinUsername(username) {
		return BuiltinUser{}, ErrBuiltinUserNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return BuiltinUser{}, err
	}
	defer tx.Rollback()
	var current BuiltinUser
	var currentHash string
	var disabledInt int
	err = tx.QueryRowContext(ctx,
		`SELECT username,display_name,email,role,password_hash,disabled,created_at,updated_at FROM builtin_users WHERE username=?`,
		username,
	).Scan(&current.Username, &current.DisplayName, &current.Email, &current.Role, &currentHash, &disabledInt, &current.CreatedAt, &current.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return BuiltinUser{}, ErrBuiltinUserNotFound
	}
	if err != nil {
		return BuiltinUser{}, err
	}
	current.Disabled = disabledInt != 0
	next := current
	if patch.DisplayName != nil {
		name := strings.TrimSpace(*patch.DisplayName)
		if name == "" {
			name = current.Username
		}
		if len([]rune(name)) > 128 {
			return BuiltinUser{}, errors.New("invalid display name")
		}
		next.DisplayName = name
	}
	if patch.Email != nil {
		email := strings.TrimSpace(*patch.Email)
		if len(email) > 254 {
			return BuiltinUser{}, errors.New("invalid email")
		}
		next.Email = email
	}
	if patch.Role != nil {
		if *patch.Role != "admin" && *patch.Role != "member" {
			return BuiltinUser{}, errors.New("invalid role")
		}
		next.Role = *patch.Role
	}
	if patch.Disabled != nil {
		next.Disabled = *patch.Disabled
	}
	if current.Role == "admin" && !current.Disabled && (next.Role != "admin" || next.Disabled) {
		var otherAdmins int
		if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM builtin_users WHERE role='admin' AND disabled=0 AND username<>?`, username).Scan(&otherAdmins); err != nil {
			return BuiltinUser{}, err
		}
		if otherAdmins == 0 {
			return BuiltinUser{}, ErrLastAdmin
		}
	}
	nextHash := currentHash
	if patch.Password != nil && *patch.Password != "" {
		nextHash, err = hashPassword(*patch.Password)
		if err != nil {
			return BuiltinUser{}, err
		}
	}
	next.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	nextDisabled := 0
	if next.Disabled {
		nextDisabled = 1
	}
	if _, err = tx.ExecContext(ctx,
		`UPDATE builtin_users SET display_name=?,email=?,role=?,password_hash=?,disabled=?,updated_at=? WHERE username=?`,
		next.DisplayName, next.Email, next.Role, nextHash, nextDisabled, next.UpdatedAt, username,
	); err != nil {
		return BuiltinUser{}, err
	}
	if err = tx.Commit(); err != nil {
		return BuiltinUser{}, err
	}
	return next, nil
}

// ChangeBuiltinPassword updates a user's password after verifying currentPassword.
func (s *Store) ChangeBuiltinPassword(ctx context.Context, username, currentPassword, newPassword string) error {
	if _, err := s.AuthenticateBuiltinUser(ctx, username, currentPassword); err != nil {
		return err
	}
	_, err := s.UpdateBuiltinUser(ctx, username, BuiltinUserUpdate{Password: &newPassword})
	return err
}

// DeleteBuiltinUser removes a local user unless doing so removes the last active admin.
func (s *Store) DeleteBuiltinUser(ctx context.Context, username string) error {
	username = NormalizeBuiltinUsername(username)
	if !ValidBuiltinUsername(username) {
		return ErrBuiltinUserNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var role string
	var disabledInt int
	err = tx.QueryRowContext(ctx, `SELECT role,disabled FROM builtin_users WHERE username=?`, username).Scan(&role, &disabledInt)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrBuiltinUserNotFound
	}
	if err != nil {
		return err
	}
	if role == "admin" && disabledInt == 0 {
		var otherAdmins int
		if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM builtin_users WHERE role='admin' AND disabled=0 AND username<>?`, username).Scan(&otherAdmins); err != nil {
			return err
		}
		if otherAdmins == 0 {
			return ErrLastAdmin
		}
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM builtin_users WHERE username=?`, username); err != nil {
		return err
	}
	return tx.Commit()
}
