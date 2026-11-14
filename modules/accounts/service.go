package accounts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	gohelper "github.com/fari-99/go-helper"
	"github.com/fari-99/go-helper/token_generator"
	"github.com/spf13/cast"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"go-api/helpers"
	"go-api/modules/models"
)

const (
	maxFailedLogins  = 5
	lockDuration     = 15 * time.Minute
	minPasswordLen   = 10
	maxPasswordBytes = 72 // bcrypt ignores anything longer
)

var (
	ErrInvalidCredentials = errors.New("invalid username or password")
	ErrSessionEnded       = errors.New("your session has ended, please log in again")
	ErrNotFound           = errors.New("account not found")
)

// LockedError is returned while an account is locked after repeated failures.
type LockedError struct{ Until time.Time }

func (e LockedError) Error() string {
	return fmt.Sprintf("too many failed logins; try again after %s", e.Until.Format(time.RFC3339))
}

// ConflictError is a refused account change (safeguards, duplicates).
type ConflictError struct{ Message string }

func (e ConflictError) Error() string { return e.Message }

// ValidationError is a bad request.
type ValidationError struct{ Message string }

func (e ValidationError) Error() string { return e.Message }

type Session struct {
	Account helpers.SessionUserData
	Token   *token_generator.SignedToken
}

type Service interface {
	Login(ctx context.Context, req *http.Request, userType, username, password string) (*Session, error)
	Refresh(ctx context.Context, req *http.Request, userType, refreshToken string) (*Session, error)
	Logout(ctx context.Context, account helpers.SessionUserData, uuid string) error
	ChangePassword(ctx context.Context, req *http.Request, account helpers.SessionUserData, current, newPassword string) (*Session, error)
	Me(ctx context.Context, account helpers.SessionUserData) (*AccountRow, error)

	List(ctx context.Context, userType string, hospitalID *uint64) ([]AccountRow, error)
	Get(ctx context.Context, userType string, id uint64) (*AccountRow, error)
	Create(ctx context.Context, userType string, input CreateAccountRequest) (*AccountRow, error)
	Update(ctx context.Context, actor helpers.SessionUserData, userType string, id uint64, input UpdateAccountRequest) (*AccountRow, error)
	ResetPassword(ctx context.Context, userType string, id uint64, password string) error

	BootstrapAdmin(ctx context.Context) error
}

type service struct {
	repo Repository
}

func NewService(repo Repository) Service {
	return service{repo: repo}
}

func accessTTL() time.Duration {
	return time.Duration(cast.ToInt(os.Getenv("SESSION_ACCESS_MINUTES"))) * time.Minute
}

// refreshExpiry: refresh tokens rotate on use with an idle limit, and a
// session never lives beyond the absolute limit from login (PRD §11.2:
// 8 hours idle, 7 days absolute).
func refreshExpiry(loginAt time.Time) time.Time {
	idle := time.Duration(cast.ToInt(os.Getenv("SESSION_IDLE_HOURS"))) * time.Hour
	if idle <= 0 {
		idle = 8 * time.Hour
	}
	absolute := time.Duration(cast.ToInt(os.Getenv("SESSION_ABSOLUTE_HOURS"))) * time.Hour
	if absolute <= 0 {
		absolute = 7 * 24 * time.Hour
	}
	expiry := time.Now().Add(idle)
	if limit := loginAt.Add(absolute); limit.Before(expiry) {
		expiry = limit
	}
	return expiry
}

func sessionAccount(userType string, row *AccountRow, loginAt time.Time) helpers.SessionUserData {
	account := helpers.SessionUserData{
		ID:                 models.IDType(row.ID),
		Username:           row.Username,
		Email:              row.Email,
		Roles:              row.Role,
		UserType:           userType,
		FullName:           row.FullName,
		MustChangePassword: row.MustChangePassword,
		LoginAt:            loginAt,
	}
	if row.HospitalID != nil {
		account.HospitalID = *row.HospitalID
	}
	return account
}

func accountUsable(row *AccountRow) bool {
	if row == nil || !row.IsActive {
		return false
	}
	return row.HospitalActive == nil || *row.HospitalActive
}

// startSession signs a token pair and stores the Redis session the token is
// tied to. A token is accepted only while that session exists.
func (s service) startSession(ctx context.Context, req *http.Request, account helpers.SessionUserData) (*Session, error) {
	jwt := token_generator.NewJwt(os.Getenv("JWT_SECRET_TOKEN"), os.Getenv("JWT_REFRESH_TOKEN"), os.Getenv("JWT_HMAC_HASH"))
	if req != nil {
		jwt = jwt.SetCtx(req)
	}
	jwt, err := jwt.SetClaim(token_generator.UserDetails{
		ID:        cast.ToString(uint64(account.ID)),
		Username:  account.Username,
		UserRoles: []string{account.Roles},
	})
	if err != nil {
		return nil, err
	}
	token, err := jwt.SignClaims()
	if err != nil {
		return nil, err
	}

	if ttl := accessTTL(); ttl > 0 {
		token.AccessExpiredAt = time.Now().Add(ttl)
	}
	token.RefreshExpiredAt = refreshExpiry(account.LoginAt)
	if token.AccessExpiredAt.After(token.RefreshExpiredAt) {
		token.AccessExpiredAt = token.RefreshExpiredAt
	}

	data := helpers.SessionData{
		Token: helpers.SessionToken{
			Uuid:             token.Uuid,
			AccessExpiredAt:  token.AccessExpiredAt,
			RefreshExpiredAt: token.RefreshExpiredAt,
		},
		UserID:        cast.ToString(uint64(account.ID)),
		UserDetails:   account,
		Authorization: true,
	}
	if req != nil {
		data.UserAgent = req.UserAgent()
		data.IPAddress = clientIP(req)
	}

	key := helpers.AccountSessionKey(account.UserType, uint64(account.ID))
	if _, err := helpers.SetupLoginSession(ctx, key, data); err != nil {
		// go-api refuses a new login once TOTAL_LOGIN_SESSION sessions are live.
		// Browsers closed without logging out keep theirs for hours, so end the
		// oldest session instead of locking the user out, then try once more.
		if !strings.Contains(err.Error(), "total login session") {
			return nil, err
		}
		if evictErr := evictOldestSession(ctx, key); evictErr != nil {
			return nil, evictErr
		}
		if _, err := helpers.SetupLoginSession(ctx, key, data); err != nil {
			return nil, err
		}
	}
	return &Session{Account: account, Token: token}, nil
}

func evictOldestSession(ctx context.Context, key string) error {
	sessions, err := helpers.GetAllSessions(ctx, key, "")
	if err != nil {
		return err
	}
	var oldest *helpers.SessionRedisData
	for i := range sessions {
		s := &sessions[i]
		if oldest == nil || sessionExpiry(s).Before(sessionExpiry(oldest)) {
			oldest = s
		}
	}
	if oldest == nil {
		return nil
	}
	_, err = helpers.RemoveRedisSession(ctx, key, oldest.Uuid)
	return err
}

func sessionExpiry(s *helpers.SessionRedisData) time.Time {
	if s.RefreshExpiredAt.After(s.AccessExpiredAt) {
		return s.RefreshExpiredAt
	}
	return s.AccessExpiredAt
}

var (
	dummyHashOnce  sync.Once
	dummyHashValue []byte
)

func dummyHash() []byte {
	dummyHashOnce.Do(func() {
		dummyHashValue, _ = bcrypt.GenerateFromPassword([]byte("not-a-real-account-password"), int(passwordCost()))
	})
	return dummyHashValue
}

func clientIP(req *http.Request) string {
	if xff := req.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	return req.RemoteAddr
}

func (s service) Login(ctx context.Context, req *http.Request, userType, username, password string) (*Session, error) {
	row, err := s.repo.FindByUsername(ctx, userType, strings.TrimSpace(username))
	if err != nil {
		return nil, err
	}
	if row == nil {
		// Same cost as a real check, so response time does not reveal usernames.
		_ = bcrypt.CompareHashAndPassword(dummyHash(), []byte(password))
		return nil, ErrInvalidCredentials
	}
	if row.LockedUntil != nil && row.LockedUntil.After(time.Now()) {
		return nil, LockedError{Until: *row.LockedUntil}
	}
	if err := helpers.PasswordAuth(row.PasswordHash, password); err != nil {
		if err := s.repo.RecordFailedLogin(ctx, userType, row.ID, maxFailedLogins, lockDuration); err != nil {
			return nil, err
		}
		return nil, ErrInvalidCredentials
	}
	if !accountUsable(row) {
		return nil, ErrInvalidCredentials
	}
	if err := s.repo.RecordLogin(ctx, userType, row.ID); err != nil {
		return nil, err
	}
	return s.startSession(ctx, req, sessionAccount(userType, row, time.Now()))
}

func (s service) Refresh(ctx context.Context, req *http.Request, userType, refreshToken string) (*Session, error) {
	claims, err := token_generator.NewJwt(os.Getenv("JWT_SECRET_TOKEN"), os.Getenv("JWT_REFRESH_TOKEN"), os.Getenv("JWT_HMAC_HASH")).
		ParseToken("refresh_token", refreshToken)
	if err != nil || claims.Uuid == "" {
		return nil, ErrSessionEnded
	}

	session, err := helpers.GetCurrentSessionRefresh(ctx, claims.Uuid)
	if err != nil || session == nil {
		// A reused (already rotated) refresh token ends the whole family.
		_, _ = helpers.CheckFamily(ctx, "", claims.Uuid)
		return nil, ErrSessionEnded
	}
	old := session.UserDetails
	if old.UserType != userType {
		return nil, ErrSessionEnded
	}
	key := helpers.AccountSessionKey(userType, uint64(old.ID))

	if isUsed, err := helpers.CheckFamily(ctx, key, claims.Uuid); err != nil || isUsed {
		return nil, ErrSessionEnded
	}

	if _, err := helpers.RemoveRedisSession(ctx, key, claims.Uuid); err != nil {
		return nil, err
	}

	row, err := s.repo.FindByID(ctx, userType, uint64(old.ID))
	if err != nil {
		return nil, err
	}
	if !accountUsable(row) || !refreshExpiry(old.LoginAt).After(time.Now()) {
		return nil, ErrSessionEnded
	}

	next, err := s.startSession(ctx, req, sessionAccount(userType, row, old.LoginAt))
	if err != nil {
		return nil, err
	}
	if err := helpers.SetFamily(ctx, key, claims.Uuid, next.Token.Uuid, next.Token.RefreshExpiredAt); err != nil {
		return nil, err
	}
	return next, nil
}

func (s service) Logout(ctx context.Context, account helpers.SessionUserData, uuid string) error {
	_, err := helpers.RemoveRedisSession(ctx, helpers.AccountSessionKey(account.UserType, uint64(account.ID)), uuid)
	return err
}

func validatePassword(password string) error {
	if len([]rune(password)) < minPasswordLen {
		return ValidationError{fmt.Sprintf("the password must be at least %d characters", minPasswordLen)}
	}
	if len(password) > maxPasswordBytes {
		return ValidationError{fmt.Sprintf("the password must be at most %d bytes", maxPasswordBytes)}
	}
	return nil
}

// passwordCost is PASSWORD_COST; go-helper's password helper requires at least 15.
func passwordCost() int8 {
	cost := cast.ToInt8(os.Getenv("PASSWORD_COST"))
	if cost < 15 {
		cost = 15
	}
	return cost
}

// hashPassword uses go-api's password helper (bcrypt, PASSWORD_COST), which also
// rejects weak passwords (zxcvbn score <= 2, judged against username and email).
func hashPassword(password, username, email string) (string, error) {
	hash, err := gohelper.GeneratePassword(gohelper.Passwords{Username: username, Email: email, Password: password}, passwordCost())
	if err != nil {
		return "", ValidationError{err.Error()}
	}
	return *hash, nil
}

// ChangePassword ends every session of the account and starts a fresh one,
// so the forced-change flag in the session is cleared too.
func (s service) ChangePassword(ctx context.Context, req *http.Request, account helpers.SessionUserData, current, newPassword string) (*Session, error) {
	row, err := s.repo.FindByID(ctx, account.UserType, uint64(account.ID))
	if err != nil {
		return nil, err
	}
	if !accountUsable(row) {
		return nil, ErrSessionEnded
	}
	if err := helpers.PasswordAuth(row.PasswordHash, current); err != nil {
		return nil, ValidationError{"the current password is wrong"}
	}
	if err := validatePassword(newPassword); err != nil {
		return nil, err
	}
	if current == newPassword {
		return nil, ValidationError{"the new password must differ from the current one"}
	}

	hash, err := hashPassword(newPassword, row.Username, row.Email)
	if err != nil {
		return nil, err
	}
	if err := s.repo.SetPassword(ctx, account.UserType, row.ID, hash, false); err != nil {
		return nil, err
	}
	if err := helpers.EndAllSessions(ctx, helpers.AccountSessionKey(account.UserType, row.ID)); err != nil {
		return nil, err
	}

	row.MustChangePassword = false
	return s.startSession(ctx, req, sessionAccount(account.UserType, row, time.Now()))
}

func (s service) Me(ctx context.Context, account helpers.SessionUserData) (*AccountRow, error) {
	row, err := s.repo.FindByID(ctx, account.UserType, uint64(account.ID))
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, ErrNotFound
	}
	return row, nil
}

// --- admin -------------------------------------------------------------------

func (s service) List(ctx context.Context, userType string, hospitalID *uint64) ([]AccountRow, error) {
	return s.repo.List(ctx, userType, hospitalID)
}

func (s service) Get(ctx context.Context, userType string, id uint64) (*AccountRow, error) {
	row, err := s.repo.FindByID(ctx, userType, id)
	if err == nil && row == nil {
		err = ErrNotFound
	}
	return row, err
}

func validRole(userType, role string) bool {
	if userType == models.UserTypePortal {
		return role == models.RoleUploader
	}
	return role == models.RoleAdmin || role == models.RoleFinance
}

func (s service) Create(ctx context.Context, userType string, input CreateAccountRequest) (*AccountRow, error) {
	if err := input.Validate(); err != nil {
		return nil, ValidationError{err.Error()}
	}
	if !validRole(userType, input.Role) {
		return nil, ValidationError{fmt.Sprintf("role %q is not valid here", input.Role)}
	}
	if err := validatePassword(input.Password); err != nil {
		return nil, err
	}
	if existing, err := s.repo.FindByUsername(ctx, userType, input.Username); err != nil {
		return nil, err
	} else if existing != nil {
		return nil, ConflictError{"this username is already taken"}
	}

	hash, err := hashPassword(input.Password, input.Username, input.Email)
	if err != nil {
		return nil, err
	}
	row := map[string]interface{}{
		"username": strings.TrimSpace(input.Username), "full_name": input.FullName, "email": input.Email,
		"password_hash": hash, "role": input.Role, "must_change_password": true,
	}
	if userType == models.UserTypePortal {
		if input.HospitalID == 0 {
			return nil, ValidationError{"hospital_id is required for a hospital account"}
		}
		var count int64
		if err := s.repo.DB().WithContext(ctx).Model(&models.Hospital{}).Where("id = ?", input.HospitalID).Count(&count).Error; err != nil {
			return nil, err
		}
		if count == 0 {
			return nil, ValidationError{"hospital not found"}
		}
		row["hospital_id"] = input.HospitalID
	}
	id, err := s.repo.Create(ctx, userType, row)
	if err != nil {
		return nil, err
	}
	return s.repo.FindByID(ctx, userType, id)
}

// Update applies admin changes with the PRD §8.3 safeguards: an admin cannot
// remove their own admin role or deactivate themselves, and the last active
// admin cannot be demoted or deactivated. Role changes and deactivation end
// the account's sessions.
func (s service) Update(ctx context.Context, actor helpers.SessionUserData, userType string, id uint64, input UpdateAccountRequest) (*AccountRow, error) {
	if input.Role != nil && !validRole(userType, *input.Role) {
		return nil, ValidationError{fmt.Sprintf("role %q is not valid here", *input.Role)}
	}

	endSessions := false
	err := s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var acc models.Account
		if err := tx.Table(tableFor(userType)).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Take(&acc).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}

		changes := map[string]interface{}{}
		if input.FullName != nil {
			changes["full_name"] = *input.FullName
		}
		if input.Email != nil {
			changes["email"] = *input.Email
		}
		demoting := input.Role != nil && *input.Role != acc.Role
		deactivating := input.IsActive != nil && !*input.IsActive && acc.IsActive
		if input.Role != nil {
			changes["role"] = *input.Role
		}
		if input.IsActive != nil {
			changes["is_active"] = *input.IsActive
		}

		if userType == models.UserTypeOffice && acc.Role == models.RoleAdmin && (demoting || deactivating) {
			if actor.UserType == models.UserTypeOffice && uint64(actor.ID) == id {
				return ConflictError{"you cannot remove your own admin role or deactivate your own account"}
			}
			var admins []uint64
			if err := tx.Table("users").Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("role = ? AND is_active AND id <> ?", models.RoleAdmin, id).Pluck("id", &admins).Error; err != nil {
				return err
			}
			if len(admins) == 0 {
				return ConflictError{"the last active admin cannot be demoted or deactivated"}
			}
		}

		if len(changes) == 0 {
			return nil
		}
		changes["updated_at"] = time.Now()
		if err := tx.Table(tableFor(userType)).Where("id = ?", id).Updates(changes).Error; err != nil {
			return err
		}
		endSessions = demoting || deactivating
		return nil
	})
	if err != nil {
		return nil, err
	}

	if endSessions {
		if err := helpers.EndAllSessions(ctx, helpers.AccountSessionKey(userType, id)); err != nil {
			return nil, err
		}
	}
	return s.repo.FindByID(ctx, userType, id)
}

// ResetPassword sets a temporary password: the user must change it at next
// login, the account is unlocked, and its sessions are ended.
func (s service) ResetPassword(ctx context.Context, userType string, id uint64, password string) error {
	if err := validatePassword(password); err != nil {
		return err
	}
	row, err := s.repo.FindByID(ctx, userType, id)
	if err != nil {
		return err
	}
	if row == nil {
		return ErrNotFound
	}
	hash, err := hashPassword(password, row.Username, row.Email)
	if err != nil {
		return err
	}
	if err := s.repo.SetPassword(ctx, userType, id, hash, true); err != nil {
		return err
	}
	return helpers.EndAllSessions(ctx, helpers.AccountSessionKey(userType, id))
}

// BootstrapAdmin creates the first admin on a fresh install (PRD §11.2) from
// BOOTSTRAP_ADMIN_USERNAME and BOOTSTRAP_ADMIN_PASSWORD_HASH (bcrypt; generate
// it with `go run ./cmd/pdfinvoices hash-password`). Ignored once any back-office
// account exists.
func (s service) BootstrapAdmin(ctx context.Context) error {
	var count int64
	if err := s.repo.DB().WithContext(ctx).Table("users").Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	username := strings.TrimSpace(os.Getenv("BOOTSTRAP_ADMIN_USERNAME"))
	hash := strings.TrimSpace(os.Getenv("BOOTSTRAP_ADMIN_PASSWORD_HASH"))
	if username == "" || hash == "" {
		return errors.New("no back-office account exists: set BOOTSTRAP_ADMIN_USERNAME and BOOTSTRAP_ADMIN_PASSWORD_HASH")
	}
	cost, err := bcrypt.Cost([]byte(hash))
	if err != nil {
		return fmt.Errorf("BOOTSTRAP_ADMIN_PASSWORD_HASH is not a bcrypt hash: %w", err)
	}
	if cost < 12 {
		return fmt.Errorf("BOOTSTRAP_ADMIN_PASSWORD_HASH has bcrypt cost %d; at least 12 is required", cost)
	}

	_, err = s.repo.Create(ctx, models.UserTypeOffice, map[string]interface{}{
		"username": username, "full_name": "Administrator", "password_hash": hash,
		"role": models.RoleAdmin, "must_change_password": true,
	})
	return err
}
