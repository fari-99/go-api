package storages

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"os"
	"strconv"
	"strings"
)

// publicIDSigLen is the number of HMAC bytes kept in a public id (128 bits).
const publicIDSigLen = 16

// SignPublicID returns the id used by the no-login routes: "<id base36>.<signature>". The
// signature is an HMAC of the id keyed by KEY_RANDOM_IMAGE, so ids can't be forged or enumerated.
// It returns "" when KEY_RANDOM_IMAGE is not set; the no-login routes are then closed.
func SignPublicID(storageID uint64) string {
	key := os.Getenv("KEY_RANDOM_IMAGE")
	if key == "" || storageID == 0 {
		return ""
	}

	id := strconv.FormatUint(storageID, 36)
	return id + "." + base64.RawURLEncoding.EncodeToString(publicIDSignature(key, id))
}

// ParsePublicID returns the storage id of a public id made by SignPublicID.
func ParsePublicID(publicID string) (uint64, bool) {
	key := os.Getenv("KEY_RANDOM_IMAGE")
	id, encodedSig, found := strings.Cut(publicID, ".")
	if key == "" || !found {
		return 0, false
	}

	sig, err := base64.RawURLEncoding.DecodeString(encodedSig)
	if err != nil || !hmac.Equal(sig, publicIDSignature(key, id)) {
		return 0, false
	}

	storageID, err := strconv.ParseUint(id, 36, 64)
	if err != nil || storageID == 0 {
		return 0, false
	}
	return storageID, true
}

func publicIDSignature(key, id string) []byte {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte("storages.public_id:" + id))
	return mac.Sum(nil)[:publicIDSigLen]
}

// shareTokenLen is the length of a share token: 32 random bytes, base64url without padding.
const shareTokenLen = 43

func newShareToken() (string, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(random), nil
}

// validShareTokenFormat skips the database for values that can't be a share token.
func validShareTokenFormat(token string) bool {
	if len(token) != shareTokenLen {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(token)
	return err == nil
}
