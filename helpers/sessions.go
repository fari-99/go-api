package helpers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/spf13/cast"

	"go-api/modules/configs"
	"go-api/modules/models"
)

const accessTokenIndex = "access_token"
const refreshTokenIndex = "refresh_token"
const plusInfinite = "+inf"
const negativeInfinite = "-inf"

type SessionToken struct {
	Uuid             string    `json:"uuid"`
	AccessExpiredAt  time.Time `json:"access_expired_at"`
	RefreshExpiredAt time.Time `json:"refresh_expired_at"`
}

type KeyRedisSessionData struct {
	KeyAccess       string
	KeyRefresh      string
	KeyTotalAccess  string
	KeyTotalRefresh string
	KeyFamily       string
}

type SessionData struct {
	Token SessionToken

	UserID        string      `json:"user_id"`
	UserDetails   interface{} `json:"user_details"`
	Authorization bool        `json:"authorization"`
	UserAgent     string      `json:"user_agent"`
	IPAddress     string      `json:"ip_address"`
}

type SessionUserData struct {
	ID           models.IDType          `json:"id"`
	Username     string                 `json:"username"`
	Email        string                 `json:"email"`
	Roles        string                 `json:"roles"`
	TwoFaEnabled bool                   `json:"two_fa_enabled"`
	TwoFaModels  *models.TwoAuthsModels `json:"two_fa_models,omitempty"`

	// Account sessions (PRD §11.2): which account table the session belongs to
	// ("office" = users, "portal" = user_portals), the account's hospital for
	// portal accounts, and the login time for the absolute session limit.
	UserType           string    `json:"user_type,omitempty"`
	HospitalID         uint64    `json:"hospital_id,omitempty"`
	FullName           string    `json:"full_name,omitempty"`
	MustChangePassword bool      `json:"must_change_password,omitempty"`
	LoginAt            time.Time `json:"login_at,omitempty"`
}

// AccountSessionKey namespaces an account's sessions by user type and account
// id, not by username: the same username may exist in both account tables.
func AccountSessionKey(userType string, accountID uint64) string {
	return fmt.Sprintf("%s:%d", userType, accountID)
}

// EndAllSessions removes every session of an account. Used by password resets,
// role changes and deactivation, so they take effect immediately.
func EndAllSessions(ctx context.Context, accountKey string) error {
	return DeleteAllSession(ctx, accountKey, "")
}

type SessionRedisData struct {
	Uuid             string          `json:"uuid"`
	IsCurrent        bool            `json:"is_current"`
	UserDetails      SessionUserData `json:"user_details"`
	UserAgent        string          `json:"user_agent"`
	IPAddress        string          `json:"ip_address"`
	AccessExpiredAt  time.Time       `json:"access_expired_at"`
	RefreshExpiredAt time.Time       `json:"refresh_expired_at"`
}

type FamilyCheck struct {
	OldUuid  string `json:"old_uuid"`
	NewUuid  string `json:"new_uuid"`
	Username string `json:"username"`
}

func getKeyRedis(username string, uuid string) KeyRedisSessionData {
	return KeyRedisSessionData{
		KeyAccess:       fmt.Sprintf("%s:%s", uuid, accessTokenIndex),      // uuid:access_token, value: device and user data
		KeyRefresh:      fmt.Sprintf("%s:%s", uuid, refreshTokenIndex),     // uuid:refresh_token, value: device and user data
		KeyTotalAccess:  fmt.Sprintf("%s:%s", username, accessTokenIndex),  // username:access_token, value: collection of uuid
		KeyTotalRefresh: fmt.Sprintf("%s:%s", username, refreshTokenIndex), // username:refresh_token, value: collection of uuid
		KeyFamily:       fmt.Sprintf("%s:%s", uuid, "family"),              // uuid:family, value: collection of old uuid
	}
}

// why using ZADD and not SADD for storing session?
// ZADD has a feature to add scoring system to sort their member, which SADD not.
// after that we use that scoring system to expired time
// then we sort the member by their score if the score less than expected value (time now unix), then they expired

// removeExpiredToken prunes sessions per token, not per session: an expired
// access token must not take a still-valid refresh token with it (that is the
// whole point of refreshing), and vice versa. A session is only removed when
// nothing valid is left of it.
func removeExpiredToken(ctx context.Context, redisSession redis.UniversalClient, username string) (err error) {
	keyRedis := getKeyRedis(username, "")
	timeNow := time.Now().Unix()
	timeNowString := cast.ToString(timeNow)

	// still alive when the other token's score (its expiry) is in the future
	isAlive := func(keyTotal, uuid string) bool {
		score, err := redisSession.ZScore(ctx, keyTotal, uuid).Result()
		return err == nil && int64(score) > timeNow
	}

	// get all expired access token
	accessTokenUuids, err := redisSession.ZRangeByScore(ctx, keyRedis.KeyTotalAccess, &redis.ZRangeBy{
		Min: negativeInfinite,
		Max: timeNowString,
	}).Result()
	if err != nil {
		return err
	}

	// get all expired refresh token
	refreshTokenUuids, err := redisSession.ZRangeByScore(ctx, keyRedis.KeyTotalRefresh, &redis.ZRangeBy{
		Min: negativeInfinite,
		Max: timeNowString,
	}).Result()
	if err != nil {
		return err
	}

	for _, accessTokenUuid := range accessTokenUuids {
		if isAlive(keyRedis.KeyTotalRefresh, accessTokenUuid) {
			// only the access token is gone, the session can still be refreshed
			uuidKeys := getKeyRedis(username, accessTokenUuid)
			redisSession.Del(ctx, uuidKeys.KeyAccess)
			redisSession.ZRem(ctx, keyRedis.KeyTotalAccess, accessTokenUuid)
			continue
		}

		_, _ = RemoveRedisSession(ctx, username, accessTokenUuid)
	}

	for _, refreshTokenUuid := range refreshTokenUuids {
		if isAlive(keyRedis.KeyTotalAccess, refreshTokenUuid) {
			// only the refresh token is gone, the access token is still usable
			uuidKeys := getKeyRedis(username, refreshTokenUuid)
			redisSession.Del(ctx, uuidKeys.KeyRefresh)
			redisSession.ZRem(ctx, keyRedis.KeyTotalRefresh, refreshTokenUuid)
			continue
		}

		_, _ = RemoveRedisSession(ctx, username, refreshTokenUuid)
	}

	return nil
}

func getTotalLogin(ctx context.Context, redisSession redis.UniversalClient, username string) (totalLoginAccessToken int64, totalLoginRefreshToken int64, err error) {
	keyRedis := getKeyRedis(username, "")

	err = removeExpiredToken(ctx, redisSession, username)
	if err != nil {
		return 0, 0, err
	}

	accessUuids, err := redisSession.ZRange(ctx, keyRedis.KeyTotalAccess, 0, -1).Result()
	if err != nil {
		return 0, 0, err
	}

	refreshUuids, err := redisSession.ZRange(ctx, keyRedis.KeyTotalRefresh, 0, -1).Result()
	if err != nil {
		return 0, 0, err
	}

	// a session is one device whether it has an access token, a refresh token
	// (access aged out, waiting to be refreshed) or both
	sessions := make(map[string]struct{}, len(accessUuids)+len(refreshUuids))
	for _, uuid := range accessUuids {
		sessions[uuid] = struct{}{}
	}
	for _, uuid := range refreshUuids {
		sessions[uuid] = struct{}{}
	}

	return int64(len(sessions)), int64(len(refreshUuids)), nil
}

func getAllUuid(ctx context.Context, username string) (accessUuids []string, refreshUuids []string, err error) {
	keyRedis := getKeyRedis(username, "")
	redisSession := configs.GetRedis(configs.REDIS_SESSION_PREFIX)

	err = removeExpiredToken(ctx, redisSession, username)
	if err != nil {
		return nil, nil, err
	}

	accessUuids, err = redisSession.ZRange(ctx, keyRedis.KeyTotalAccess, 0, -1).Result()
	if err != nil {
		return nil, nil, err
	}

	refreshUuids, err = redisSession.ZRange(ctx, keyRedis.KeyTotalRefresh, 0, -1).Result()
	if err != nil {
		return nil, nil, err
	}

	return accessUuids, refreshUuids, nil
}

func setRedisSession(ctx context.Context, username string, data SessionData) error {
	redisSession := configs.GetRedis(configs.REDIS_SESSION_PREFIX)

	userDetails, _ := data.UserDetails.(*models.Users)
	sessionRedisData := SessionRedisData{
		Uuid:             data.Token.Uuid,
		UserAgent:        data.UserAgent,
		IPAddress:        data.IPAddress,
		AccessExpiredAt:  data.Token.AccessExpiredAt,
		RefreshExpiredAt: data.Token.RefreshExpiredAt,
	}
	if account, ok := data.UserDetails.(SessionUserData); ok {
		sessionRedisData.UserDetails = account
	} else if userDetails != nil {
		sessionRedisData.UserDetails = SessionUserData{
			ID:           userDetails.ID,
			Username:     userDetails.Username,
			Email:        userDetails.Email,
			Roles:        userDetails.Roles,
			TwoFaEnabled: userDetails.TwoFaEnabled,
			TwoFaModels:  userDetails.TwoFaModels,
		}
	}
	dataMarshal, _ := json.Marshal(sessionRedisData)

	keyRedis := getKeyRedis(username, data.Token.Uuid)

	err := redisSession.Set(ctx, keyRedis.KeyAccess, string(dataMarshal), getTimeDuration(data.Token.AccessExpiredAt)).Err() // automatically expired
	if err != nil {
		return fmt.Errorf("error set redis session access token, err := %s", err.Error())
	}

	// zero RefreshExpiredAt means the session has no refresh token (login without remember me)
	hasRefresh := !data.Token.RefreshExpiredAt.IsZero()
	if hasRefresh {
		err = redisSession.Set(ctx, keyRedis.KeyRefresh, string(dataMarshal), getTimeDuration(data.Token.RefreshExpiredAt)).Err() // automatically expired
		if err != nil {
			return fmt.Errorf("error set redis session refresh token, err := %s", err.Error())
		}
	}

	err = redisSession.ZAdd(ctx, keyRedis.KeyTotalAccess, redis.Z{
		Score:  float64(data.Token.AccessExpiredAt.Unix()), // as expired time, set on env (default 1 day)
		Member: data.Token.Uuid,
	}).Err()
	if err != nil {
		return err
	}

	if !hasRefresh {
		return nil
	}

	err = redisSession.ZAdd(ctx, keyRedis.KeyTotalRefresh, redis.Z{
		Score:  float64(data.Token.RefreshExpiredAt.Unix()), // as expired time, set on env (default 30 day)
		Member: data.Token.Uuid,
	}).Err()
	if err != nil {
		return err
	}

	return nil
}

func GetAllSessions(ctx context.Context, username string, currentUuid string) ([]SessionRedisData, error) {
	// getAllUuid already prunes any uuid whose refresh token has expired, so
	// everything left here is, by definition, not an expired session.
	accessUuids, refreshUuids, err := getAllUuid(ctx, username)
	if err != nil {
		return nil, err
	}

	// sessions without a refresh token (login without remember me) only exist
	// in the access set, so list those too.
	seen := make(map[string]struct{}, len(refreshUuids))
	for _, refreshUuid := range refreshUuids {
		seen[refreshUuid] = struct{}{}
	}
	for _, accessUuid := range accessUuids {
		if _, ok := seen[accessUuid]; !ok {
			refreshUuids = append(refreshUuids, accessUuid)
		}
	}

	redisSession := configs.GetRedis(configs.REDIS_SESSION_PREFIX)
	keyRedis := getKeyRedis(username, "")

	var sessions []SessionRedisData
	for _, refreshUuid := range refreshUuids {
		// the access token key can age out before the refresh key does (access
		// lifetime is much shorter); both were written with the same payload,
		// so fall back to the refresh copy instead of dropping a live session.
		session, err := GetCurrentSession(ctx, refreshUuid)
		if err != nil {
			session, err = GetCurrentSessionRefresh(ctx, refreshUuid)
			if err != nil {
				continue // genuinely gone (race with expiry/removal) - not something to surface as a device
			}
		}

		session.Uuid = refreshUuid
		session.IsCurrent = refreshUuid == currentUuid

		// the zset score *is* the expiry (that's what removeExpiredToken prunes
		// against), so read it from there instead of keeping a second copy that
		// could drift out of sync with it.
		if score, err := redisSession.ZScore(ctx, keyRedis.KeyTotalAccess, refreshUuid).Result(); err == nil {
			session.AccessExpiredAt = time.Unix(int64(score), 0)
		}
		if score, err := redisSession.ZScore(ctx, keyRedis.KeyTotalRefresh, refreshUuid).Result(); err == nil {
			session.RefreshExpiredAt = time.Unix(int64(score), 0)
		}

		sessions = append(sessions, *session)
	}

	return sessions, nil
}

func CheckToken(ctx context.Context, username, uuid string) (isExistAccess, isExistRefresh bool, err error) {
	keyRedis := getKeyRedis(username, uuid)
	redisSession := configs.GetRedis(configs.REDIS_SESSION_PREFIX)

	resultAccess, err := redisSession.Exists(ctx, keyRedis.KeyAccess).Result()
	if err != nil {
		return false, false, err
	}

	resultRefresh, err := redisSession.Exists(ctx, keyRedis.KeyRefresh).Result()
	if err != nil {
		return false, false, err
	}

	return resultAccess > 0, resultRefresh > 0, nil
}

func SetupLoginSession(ctx context.Context, username string, data SessionData) (totalLogin int64, err error) {
	// check if login session > total session that allowed to login
	// if more, then return error that new session can't be created because you have device already connected
	// if less, then
	// 1. set redis session uuid (set uuid:access_token data) (set uuid:refresh_token data)
	// 2. put redis session uuid using zadd (zadd username:access_token uuid) (zadd username:refresh_token uuid)
	// 3. get total login using zcard (zcard username:access_token) (zcard username:refresh_token)
	// 4. return total login

	redisSession := configs.GetRedis(configs.REDIS_SESSION_PREFIX)
	totalLoginAccessToken, _, err := getTotalLogin(ctx, redisSession, username)
	if err != nil {
		return 0, err
	}

	if totalLoginAccessToken >= cast.ToInt64(os.Getenv("TOTAL_LOGIN_SESSION")) {
		return totalLogin, fmt.Errorf("total login session are more than allowed, logout one of your session from one of your device, or delete all sessions")
	}

	err = setRedisSession(ctx, username, data)
	if err != nil {
		return 0, err
	}

	totalLoginAccessToken, _, err = getTotalLogin(ctx, redisSession, username)
	if err != nil {
		return 0, err
	}

	return totalLoginAccessToken, err
}

func RemoveRedisSession(ctx context.Context, username, uuid string) (totalLogin int64, err error) {
	// 1. delete redis session uuid (del uuid:access_token) (del uuid:refresh_token)
	// 2. delete redis member using zrem (zrem username:access_token uuid) (zrem username:refresh_token uuid)
	// 3. get total login using zcard (zcard username:access_token) (zcard username:refresh_token)
	// 4. return total login

	keyRedis := getKeyRedis(username, uuid)

	redisSession := configs.GetRedis(configs.REDIS_SESSION_PREFIX)
	err = redisSession.Del(ctx, keyRedis.KeyAccess).Err() // delete access token redis
	if err != nil {
		return 0, err
	}

	err = redisSession.Del(ctx, keyRedis.KeyRefresh).Err() // delete refresh token redis
	if err != nil {
		return 0, err
	}

	err = redisSession.ZRem(ctx, keyRedis.KeyTotalAccess, uuid).Err() // delete access token member redis
	if err != nil {
		return 0, err
	}

	err = redisSession.ZRem(ctx, keyRedis.KeyTotalRefresh, uuid).Err() // delete refresh token member redis
	if err != nil {
		return 0, err
	}

	totalLoginAccessToken, _, err := getTotalLogin(ctx, redisSession, username)
	if err != nil {
		return 0, err
	}

	return totalLoginAccessToken, nil
}

func DeleteAllSession(ctx context.Context, username string, uuid string) (err error) {
	// 1. get all members using zmembers (zmembers username:access_token) (zmembers username:refresh_token)
	// 2. delete redis session by -looping- uuid from zmembers using del (del uuid:access_token) (del uuid:refresh_token)
	// 3. delete redis member using del (del username:access_token) (del username:refresh_token)
	// 4. get total login using scard (scard username:access_token) (scard username:refresh_token)
	accessUuids, refreshUuids, err := getAllUuid(ctx, username)

	for _, accessUuid := range accessUuids {
		if accessUuid == uuid { // exclude current session
			continue
		}

		_, err = RemoveRedisSession(ctx, username, accessUuid)
		if err != nil {
			return err
		}
	}

	for _, refreshUuid := range refreshUuids {
		if refreshUuid == uuid { // exclude current session
			continue
		}

		_, err = RemoveRedisSession(ctx, username, refreshUuid)
		if err != nil {
			return err
		}
	}

	return err
}

// using family as refresh token rotation check
// Flow:
// 1. User-A login and got his AT (Access Token) 1 and RT (Refresh Token) 1
// 2. User-B got RT 1
// 3. User-B use RT 1 to get new AT and RT, which System return AT 2 and RT 2
// 4. User-A try to access something using AT 1, which System return error, because AT 1 already refreshed
// 5. User-A use RT 1 to get new AT and RT, which System return error, because RT 1 already refreshed
// 5.1. because RT 1 already used to refresh token, and someone else using it again, System will flag this token
// 5.2. System delete RT 1 family token, which deleting AT 2 and RT 2 token from System
// 5.3. System ask User-A to re-authenticate (re-login) to get new token
// 6. User-A login and got his new AT 3 and RT 3
// On the System:
// 1. if refresh token used, check if refresh uuid already in the family
// 1.a. if it already in the family, then delete new Access Token, Refresh Token, and family member
// 1.b. if not already in the family, then ok :thumbs:!

// SetFamily set family
func SetFamily(ctx context.Context, username, oldUuid, newUuid string, expiration time.Time) (err error) {
	// set uuid to family using set (set old_uuid:family new_uuid)
	dataFamily := FamilyCheck{
		OldUuid:  oldUuid,
		NewUuid:  newUuid,
		Username: username,
	}

	dataMarshal, _ := json.Marshal(dataFamily)

	keyRedis := getKeyRedis(username, oldUuid)
	redisSession := configs.GetRedis(configs.REDIS_SESSION_PREFIX)
	_, err = redisSession.Set(ctx, keyRedis.KeyFamily, string(dataMarshal), getTimeDuration(expiration)).Result()
	if err != nil {
		return err
	}

	return nil
}

// CheckFamily check family
func CheckFamily(ctx context.Context, username, oldUuid string) (isUsed bool, err error) {
	// check if old_uuid already used, by set (set old_uuid:family old_uuid)
	keyRedis := getKeyRedis(username, oldUuid)
	redisSession := configs.GetRedis(configs.REDIS_SESSION_PREFIX)

	// check if old_uuid is in the family that already refreshed
	familyDataMarshal, err := redisSession.Get(ctx, keyRedis.KeyFamily).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return false, err
	} else if errors.Is(err, redis.Nil) {
		// if not found, then old_uuid is a new_uuid
		return false, nil
	}

	var familyData FamilyCheck
	_ = json.Unmarshal([]byte(familyDataMarshal), &familyData)

	// because there is old uuid, delete new access token and refresh token
	_, err = RemoveRedisSession(ctx, familyData.Username, familyData.NewUuid)
	if err != nil {
		return true, err
	}

	// delete current family
	redisSession.Del(ctx, keyRedis.KeyFamily)

	return true, nil
}

// GetCurrentSession returns the full session data (user + device info) from the access token key.
func GetCurrentSession(ctx context.Context, uuidIdentifier string) (*SessionRedisData, error) {
	keyRedis := getKeyRedis("", uuidIdentifier)

	redisSession := configs.GetRedis(configs.REDIS_SESSION_PREFIX)
	redisData, err := redisSession.Get(ctx, keyRedis.KeyAccess).Result()
	if err != nil {
		return nil, err
	}

	var sessionData SessionRedisData
	_ = json.Unmarshal([]byte(redisData), &sessionData)

	return &sessionData, nil
}

// GetCurrentSessionRefresh returns the full session data (user + device info) from the refresh token key.
func GetCurrentSessionRefresh(ctx context.Context, uuidIdentifier string) (*SessionRedisData, error) {
	keyRedis := getKeyRedis("", uuidIdentifier)

	redisSession := configs.GetRedis(configs.REDIS_SESSION_PREFIX)
	redisData, err := redisSession.Get(ctx, keyRedis.KeyRefresh).Result()
	if err != nil {
		return nil, err
	}

	var sessionData SessionRedisData
	_ = json.Unmarshal([]byte(redisData), &sessionData)

	return &sessionData, nil
}

// GetCurrentUser returns the user model from the access token session.
func GetCurrentUser(ctx context.Context, uuidIdentifier string) (*models.Users, error) {
	sessionData, err := GetCurrentSession(ctx, uuidIdentifier)
	if err != nil {
		return nil, err
	}

	return sessionUserDataToModel(sessionData.UserDetails), nil
}

// GetCurrentUserRefresh returns the user model from the refresh token session.
func GetCurrentUserRefresh(ctx context.Context, uuidIdentifier string) (*models.Users, error) {
	sessionData, err := GetCurrentSessionRefresh(ctx, uuidIdentifier)
	if err != nil {
		return nil, err
	}

	return sessionUserDataToModel(sessionData.UserDetails), nil
}

func sessionUserDataToModel(u SessionUserData) *models.Users {
	return &models.Users{
		Base:         models.Base{ID: u.ID},
		Username:     u.Username,
		Email:        u.Email,
		Roles:        u.Roles,
		TwoFaEnabled: u.TwoFaEnabled,
		TwoFaModels:  u.TwoFaModels,
	}
}

func getTimeDuration(input interface{}) time.Duration {
	var target time.Time

	switch v := input.(type) {
	case int64:
		target = time.Unix(v, 0)
	case time.Time:
		target = v
	default:
		panic(fmt.Sprintf("unsupported type: %T", input))
	}

	return target.Sub(time.Now())
}
