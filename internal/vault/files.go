package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sync"

	"github.com/zalando/go-keyring"
)

// keyAccount names the one Keychain item that holds the files' key.
const keyAccount = "key"

// fileName is a server ID, the only name a session file has.
var fileName = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ErrDamaged is a session file that cannot be read back: a new sign-in replaces it.
var ErrDamaged = errors.New("stored session is damaged")

// Store is a folder of session files, one per server ID, and beside it a
// folder of secrets files, also one per server ID.
type Store struct {
	dir string
	// secretsMu serializes changes to a secrets file, each a read and a write.
	secretsMu sync.Mutex

	// mu guards aead only; no file I/O happens under it, and Keychain
	// I/O only while the key is read once.
	mu   sync.Mutex
	aead cipher.AEAD
}

// NewStore keeps sessions in dir, and secrets in the folder "secrets" beside it.
func NewStore(dir string) *Store { return &Store{dir: dir} }

// Ready reports whether the Keychain gives out the files' key.
func (s *Store) Ready() error {
	_, err := s.cipher()
	return err
}

// Load returns the session saved for id, or nil if there is none.
func (s *Store) Load(id string) (*Session, error) {
	path, err := s.path(id)
	if err != nil {
		return nil, err
	}
	plain, err := s.open(path, id)
	if plain == nil || err != nil {
		return nil, err
	}
	var session Session
	if err := json.Unmarshal(plain, &session); err != nil || session.Token == nil || session.Token.AccessToken == "" {
		return nil, ErrDamaged
	}
	return &session, nil
}

// Save writes id's session.
func (s *Store) Save(id string, session *Session) error {
	path, err := s.path(id)
	if err != nil {
		return err
	}
	plain, err := json.Marshal(session)
	if err != nil {
		return err
	}
	return s.seal(path, id, plain)
}

// open reads and decrypts the file at path, sealed with data; nil if there is none.
func (s *Store) open(path, data string) ([]byte, error) {
	sealed, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	a, err := s.cipher()
	if err != nil {
		return nil, err
	}
	size := a.NonceSize()
	if len(sealed) < size {
		return nil, ErrDamaged
	}
	plain, err := a.Open(nil, sealed[:size], sealed[size:], []byte(data))
	if err != nil {
		return nil, ErrDamaged
	}
	return plain, nil
}

// seal encrypts plain, bound to data, and writes it to path: it writes a
// temporary file and renames it over path, so the rename is the commit.
func (s *Store) seal(path, data string, plain []byte) error {
	a, err := s.cipher()
	if err != nil {
		return err
	}
	nonce := make([]byte, a.NonceSize())
	rand.Read(nonce)
	sealed := a.Seal(nonce, nonce, plain, []byte(data))
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".write-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(sealed); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Delete removes id's session. None is no error.
func (s *Store) Delete(id string) error {
	path, err := s.path(id)
	if err != nil {
		return err
	}
	return remove(path)
}

// remove deletes the file at path. None is no error.
func remove(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Store) path(id string) (string, error) {
	if !fileName.MatchString(id) {
		return "", fmt.Errorf("session name %q is not a server ID", id)
	}
	return filepath.Join(s.dir, id), nil
}

// cipher returns the files' cipher, creating the Keychain key on first use.
func (s *Store) cipher() (cipher.AEAD, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.aead != nil {
		return s.aead, nil
	}
	encoded, err := keyring.Get(service, keyAccount)
	if errors.Is(err, keyring.ErrNotFound) {
		fresh := make([]byte, 32)
		rand.Read(fresh)
		encoded = hex.EncodeToString(fresh)
		err = keyring.Set(service, keyAccount, encoded)
	}
	if err != nil {
		return nil, err
	}
	secret, err := hex.DecodeString(encoded)
	if err != nil || len(secret) != 32 {
		return nil, errors.New("the Keychain key for sessions is damaged")
	}
	block, err := aes.NewCipher(secret)
	if err != nil {
		return nil, err
	}
	a, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	s.aead = a
	return a, nil
}
