package registry

import (
	"strings"

	"github.com/highcard-dev/druid-cli/internal/core/domain"
	"oras.land/oras-go/v2/registry/remote/auth"
)

type CredentialStore struct {
	registries []domain.RegistryCredential
}

func NewCredentialStore(registries []domain.RegistryCredential) *CredentialStore {
	return &CredentialStore{registries: registries}
}

func (s *CredentialStore) CredentialForRepo(repoURL string) (auth.Credential, error) {
	repoURL = normalizeRegistryPrefix(repoURL)

	var bestMatch *domain.RegistryCredential
	bestLen := 0

	for i := range s.registries {
		reg := &s.registries[i]
		host := normalizeRegistryPrefix(reg.Host)
		if (repoURL == host || strings.HasPrefix(repoURL, host+"/")) && len(host) > bestLen {
			bestMatch = reg
			bestLen = len(host)
		}
	}

	if bestMatch == nil || bestMatch.Username == "" || bestMatch.Password == "" {
		return auth.EmptyCredential, nil
	}

	return auth.Credential{
		Username: bestMatch.Username,
		Password: bestMatch.Password,
	}, nil
}

func (s *CredentialStore) HasCredentials() bool {
	return len(s.registries) > 0
}

func (s *CredentialStore) Credentials() []domain.RegistryCredential {
	out := make([]domain.RegistryCredential, len(s.registries))
	copy(out, s.registries)
	return out
}

func normalizeRegistryPrefix(value string) string {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, "https://")
	value = strings.TrimPrefix(value, "http://")
	return strings.TrimRight(value, "/")
}
