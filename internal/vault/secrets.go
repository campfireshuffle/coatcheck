package vault

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
)

// Secret is the kind of a value the user typed for a server: what it
// authenticates with, which the config never holds.
type Secret string

const (
	ClientSecret Secret = "client_secret" // a pre-registered OAuth client's
	APIKey       Secret = "api_key"
)

// Owner is what a server's secrets were typed for: the origin of its URL,
// and its configured client_id ("" for none). They are for that owner only.
type Owner struct {
	Origin   string `json:"origin"`
	ClientID string `json:"client_id,omitempty"`
}

// secrets is a server's secrets file, secrets/<server id>, sealed like a
// session but bound to "secrets/<id>", so neither decrypts as the other.
//
// Lifetimes:
//   - Values: set by SetSecret, for Owner. Invalidated by another owner: a
//     read for one gets nothing. Deleted when cleared, by SetSecret for
//     another owner, by KeepSecrets when the server's origin or client_id
//     changes, or its api_key is added (the client secret) or removed (the
//     API key) (any config apply, by hand or not) or the file is damaged, and
//     by DeleteSecrets when the server is removed or stops being a URL. A
//     sign-out keeps them.
//   - Issuer: set by BindIssuer just before the client secret is first
//     sent to an authorization server, by a code exchange or a refresh,
//     whatever the answer; never on a read, or a sign-in that ended before
//     its code exchange. Invalidated by nothing: the client secret then
//     goes to that authorization server only. Deleted when the client
//     secret is set again, and with the values.
type secrets struct {
	Owner
	Issuer string            `json:"issuer,omitempty"`
	Values map[Secret]string `json:"values"`
}

// ClientSecret returns id's client secret for owner, or "" if it has none,
// and the authorization server it is bound to, or "" if none yet.
func (s *Store) ClientSecret(id string, owner Owner) (secret, issuer string, err error) {
	file, err := s.secrets(id)
	if err != nil || file.Owner != owner {
		return "", "", err
	}
	return file.Values[ClientSecret], file.Issuer, nil
}

// BindIssuer binds id's client secret to issuer, the authorization server
// it is about to be sent to, if it is still secret and not bound yet.
func (s *Store) BindIssuer(id string, owner Owner, secret, issuer string) error {
	if secret == "" {
		return nil // a public client's sign-in binds nothing
	}
	s.secretsMu.Lock()
	defer s.secretsMu.Unlock()
	file, err := s.secrets(id)
	if err != nil || file.Owner != owner || file.Values[ClientSecret] != secret || file.Issuer != "" {
		return err
	}
	file.Issuer = issuer
	return s.saveSecrets(id, file)
}

// Secret returns id's secret of this kind for owner, or "" if it has none.
func (s *Store) Secret(id string, owner Owner, kind Secret) (string, error) {
	file, err := s.secrets(id)
	if err != nil || file.Owner != owner {
		return "", err
	}
	return file.Values[kind], nil
}

// SetSecret keeps value as id's secret of this kind for owner, or clears
// it when value is "". The secrets that id has for another owner are dropped.
func (s *Store) SetSecret(id string, owner Owner, kind Secret, value string) error {
	if kind != ClientSecret && kind != APIKey {
		return fmt.Errorf("no secret of kind %q", kind)
	}
	s.secretsMu.Lock()
	defer s.secretsMu.Unlock()
	file, err := s.secrets(id)
	if err != nil && !errors.Is(err, ErrDamaged) {
		return err
	}
	if file.Owner != owner {
		file = secrets{Owner: owner}
	}
	if file.Values == nil {
		file.Values = map[Secret]string{}
	}
	file.Values[kind] = value
	if value == "" {
		delete(file.Values, kind)
	}
	if kind == ClientSecret {
		file.Issuer = "" // a new secret is bound by its own first exchange
	}
	return s.saveSecrets(id, file)
}

// KeepSecrets deletes id's secrets unless they are for owner, what the
// server is now, and of kind, the one it takes now: a secret is never sent
// to another origin, or as another client, and an API key goes with the
// server's api_key. A damaged file is deleted too.
func (s *Store) KeepSecrets(id string, owner Owner, kind Secret) error {
	s.secretsMu.Lock()
	defer s.secretsMu.Unlock()
	file, err := s.secrets(id)
	switch {
	case err != nil && !errors.Is(err, ErrDamaged):
		return err
	case err != nil || file.Owner != owner:
		return s.saveSecrets(id, secrets{})
	}
	stale := false
	for other := range file.Values {
		if other != kind {
			delete(file.Values, other)
			stale = true
		}
	}
	if !stale {
		return nil
	}
	if kind != ClientSecret {
		file.Issuer = "" // it binds the client secret, just deleted
	}
	return s.saveSecrets(id, file)
}

// DeleteSecrets deletes id's secrets. None is no error.
func (s *Store) DeleteSecrets(id string) error {
	s.secretsMu.Lock()
	defer s.secretsMu.Unlock()
	return s.saveSecrets(id, secrets{})
}

// secrets reads id's secrets file; none is an empty one.
func (s *Store) secrets(id string) (secrets, error) {
	var file secrets
	path, err := s.secretsPath(id)
	if err != nil {
		return file, err
	}
	plain, err := s.open(path, secretsData+id)
	if plain == nil || err != nil {
		return file, err
	}
	if json.Unmarshal(plain, &file) != nil {
		return secrets{}, ErrDamaged
	}
	return file, nil
}

// saveSecrets writes id's secrets file, or deletes it when it holds none.
// The caller holds s.secretsMu.
func (s *Store) saveSecrets(id string, file secrets) error {
	path, err := s.secretsPath(id)
	if err != nil {
		return err
	}
	if len(file.Values) == 0 {
		return remove(path)
	}
	plain, err := json.Marshal(file)
	if err != nil {
		return err
	}
	return s.seal(path, secretsData+id, plain)
}

// secretsData binds a secrets file to its kind, so it never decrypts as a session.
const secretsData = "secrets/"

func (s *Store) secretsPath(id string) (string, error) {
	if !fileName.MatchString(id) {
		return "", fmt.Errorf("secrets name %q is not a server ID", id)
	}
	return filepath.Join(filepath.Dir(s.dir), "secrets", id), nil
}
