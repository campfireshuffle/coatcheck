// Package vault keeps OAuth sessions in the macOS Keychain.
//
// go-keyring drives /usr/bin/security, so Keychain access rules point at
// Apple's binary and survive coatcheck upgrades without new prompts.
package vault

import (
	"encoding/json"
	"errors"

	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

const service = "coatcheck"

// Session is everything needed to refresh a token without signing in again.
type Session struct {
	ClientID     string           `json:"client_id"`
	ClientSecret string           `json:"client_secret,omitempty"`
	AuthURL      string           `json:"auth_url"`
	TokenURL     string           `json:"token_url"`
	AuthStyle    oauth2.AuthStyle `json:"auth_style"`
	RedirectURL  string           `json:"redirect_url"`
	Scopes       []string         `json:"scopes,omitempty"`
	Token        *oauth2.Token    `json:"token"`
}

func (s *Session) Config() *oauth2.Config {
	return &oauth2.Config{
		ClientID:     s.ClientID,
		ClientSecret: s.ClientSecret,
		Endpoint: oauth2.Endpoint{
			AuthURL:   s.AuthURL,
			TokenURL:  s.TokenURL,
			AuthStyle: s.AuthStyle,
		},
		RedirectURL: s.RedirectURL,
		Scopes:      s.Scopes,
	}
}

func NewSession(cfg *oauth2.Config, tok *oauth2.Token) *Session {
	return &Session{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		AuthURL:      cfg.Endpoint.AuthURL,
		TokenURL:     cfg.Endpoint.TokenURL,
		AuthStyle:    cfg.Endpoint.AuthStyle,
		RedirectURL:  cfg.RedirectURL,
		Scopes:       cfg.Scopes,
		Token:        tok,
	}
}

// Load returns the stored session for key, or nil if there is none.
func Load(key string) (*Session, error) {
	raw, err := keyring.Get(service, key)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s Session
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return nil, err
	}
	return &s, nil
}

func Save(key string, s *Session) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return keyring.Set(service, key, string(raw))
}

func Delete(key string) error {
	err := keyring.Delete(service, key)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}
