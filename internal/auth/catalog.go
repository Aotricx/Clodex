package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// CatalogScope binds a cached model catalog to the workspace, user, and plan
// of the access credentials without serializing these claims or the bearer.
func (c Credentials) CatalogScope() string {
	claims, err := ParseJWTClaims(c.accessToken)
	if err != nil || c.accountID == "" && claims.ChatGPTUserID == "" {
		return ""
	}
	identity := fmt.Sprintf("%q\n%q\n%q", c.accountID, claims.ChatGPTUserID, claims.Plan)
	digest := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(digest[:])
}

// CatalogScope reads the current scope without refreshing credentials.
func (s *Store) CatalogScope() string {
	if s == nil {
		return ""
	}
	file, err := s.Read()
	if err != nil {
		return ""
	}
	credentials, err := credentialsFromFile(file)
	if err != nil {
		return ""
	}
	return credentials.CatalogScope()
}
