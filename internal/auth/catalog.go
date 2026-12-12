package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
)

// CatalogScope binds a cached model catalog to the workspace, user, and plan
// of the access credentials without serializing these claims or the bearer.
func (c Credentials) CatalogScope() string {
	return c.catalogScope
}

func catalogScope(account, user, plan string) string {
	if account == "" && user == "" {
		return ""
	}
	identity := fmt.Sprintf("%q\n%q\n%q", account, user, plan)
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
	return file.CatalogScope()
}

// CatalogScope uses the same file snapshot as the auth summary.
func (file *File) CatalogScope() string {
	credentials, err := credentialsFromFile(file)
	if err != nil {
		return ""
	}
	return credentials.CatalogScope()
}

// StoreID distinguishes simultaneous CODEX_HOME profiles during local
// proxy reuse without disclosing a filesystem path or account identifier.
func (s *Store) StoreID() (string, error) {
	path, err := filepath.Abs(s.Path)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(path))
	return hex.EncodeToString(digest[:]), nil
}
