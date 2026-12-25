package auth

import (
	"log/slog"

	"github.com/campfireshuffle/coatcheck/internal/config"
	"github.com/campfireshuffle/coatcheck/internal/vault"
)

// storeError logs the credential store's own error, which may quote what
// it holds, and returns one that does not. It is nil for nil.
func storeError(err error) error {
	if err == nil {
		return nil
	}
	slog.Warn("credential store failed", "error", err)
	return &Error{Cause: "credential store unavailable"}
}

// owner is who a server's secrets are for.
func owner(serverURL, clientID string) vault.Owner {
	return vault.Owner{Origin: vault.Origin(serverURL), ClientID: clientID}
}

// SetSecret keeps value as the server's secret of this kind, for
// serverURL's origin and the configured clientID only, or clears it when
// value is "". Nothing gives a secret back: HasSecret says whether one is
// set. A secret lasts until it is cleared, the server is removed or stops
// being a URL (ForgetSecrets), or the server moves to another origin or
// client ID or adds or removes its api_key (KeepSecrets). A sign-out keeps it.
func (m *Manager) SetSecret(id, serverURL, clientID string, kind vault.Secret, value string) error {
	return storeError(m.store.SetSecret(id, owner(serverURL, clientID), kind, value))
}

// HasSecret reports whether the server has a secret of this kind for
// serverURL's origin and clientID.
func (m *Manager) HasSecret(id, serverURL, clientID string, kind vault.Secret) (bool, error) {
	value, err := m.store.Secret(id, owner(serverURL, clientID), kind)
	return value != "", storeError(err)
}

// APIKey returns the server's API key for serverURL's origin, or "" if it
// has none. Only the proxy reads it, to send it upstream.
func (m *Manager) APIKey(id, serverURL string) (string, error) {
	key, err := m.store.Secret(id, owner(serverURL, ""), vault.APIKey)
	return key, storeError(err)
}

// KeepSecrets deletes the server's secrets unless they were set for it as
// it is now: at serverURL's origin, with in's client_id, and of the kind it
// takes, its API key with an api_key and its client secret otherwise. Config
// edits, by hand or not, call it; until then, a secret for another owner is
// never read. A server with an api_key signs in with it, not with OAuth:
// its OAuth sign-in ends, and a removed api_key does not bring it back.
func (m *Manager) KeepSecrets(id, serverURL string, in config.SignIn) error {
	kind := vault.ClientSecret
	if in.APIKey != "" {
		kind = vault.APIKey
		if err := m.SignOut(id); err != nil {
			return err
		}
	}
	return storeError(m.store.KeepSecrets(id, owner(serverURL, in.ClientID), kind))
}

// CopyClientSecret gives server to the client secret of server from, and
// the authorization server it is bound to, for a copy of from at
// serverURL with clientID: the secret is the app's, not the account's.
// Without one, it does nothing.
func (m *Manager) CopyClientSecret(from, to, serverURL, clientID string) error {
	o := owner(serverURL, clientID)
	secret, issuer, err := m.store.ClientSecret(from, o)
	if err == nil && secret != "" {
		err = m.store.SetSecret(to, o, vault.ClientSecret, secret)
	}
	if err == nil && issuer != "" {
		err = m.store.BindIssuer(to, o, secret, issuer)
	}
	return storeError(err)
}

// ForgetSecrets deletes the server's secrets, as when it is removed.
func (m *Manager) ForgetSecrets(id string) error {
	return storeError(m.store.DeleteSecrets(id))
}
