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
	"strings"
	"sync"
	"uuid"

	"github.com/zalando/go-keyring"

	"github.com/campfireshuffle/coatcheck/internal/files"
)

// service and keyAccount name the one Keychain item, which holds the files' key.
const service, keyAccount = "coatcheck", "key"

// ErrDamaged is a session file that cannot be read back: a new sign-in replaces it.
var ErrDamaged = errors.New("stored session is damaged")

// Store is a folder of session files, one per server ID, and beside it a
// folder of secrets files, also one per server ID. A file's name, "<id>" or
// "secrets/<id>", is sealed into it, so it decrypts under no other.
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
	var session *Session
	err := s.read(id, &session)
	if err == nil && session != nil && (session.Token == nil || session.Token.AccessToken == "") {
		err = ErrDamaged
	}
	if err != nil {
		return nil, err
	}
	return session, nil
}

// Save writes id's session.
func (s *Store) Save(id string, session *Session) error { return s.write(id, session) }

// Delete removes id's session. None is no error.
func (s *Store) Delete(id string) error { return s.remove(id) }

// read decrypts the file into value, and leaves value alone if there is none.
func (s *Store) read(name string, value any) error {
	path, err := s.path(name)
	if err != nil {
		return err
	}
	sealed, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	a, err := s.cipher()
	if err != nil {
		return err
	}
	plain, err := a.Open(nil, nil, sealed, []byte(name))
	if err != nil || json.Unmarshal(plain, value) != nil {
		return ErrDamaged
	}
	return nil
}

// write encrypts value into a new file and renames it into place: the
// rename is the commit.
func (s *Store) write(name string, value any) error {
	path, err := s.path(name)
	if err != nil {
		return err
	}
	plain, err := json.Marshal(value)
	if err != nil {
		return err
	}
	a, err := s.cipher()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return files.Replace(path, 0o600, a.Seal(nil, nil, plain, []byte(name)))
}

func (s *Store) remove(name string) error {
	path, err := s.path(name)
	if err != nil {
		return err
	}
	if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Store) path(name string) (string, error) {
	id, secret := strings.CutPrefix(name, secretsFolder)
	if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id {
		return "", fmt.Errorf("file name %q is not a server ID", id)
	}
	if secret {
		return filepath.Join(filepath.Dir(s.dir), name), nil
	}
	return filepath.Join(s.dir, name), nil
}

// cipher returns the files' cipher, creating the Keychain key on first use.
// It puts a random nonce before each ciphertext.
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
	key, err := hex.DecodeString(encoded)
	if err != nil || len(key) != 32 {
		return nil, errors.New("the Keychain key for sessions is damaged")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	s.aead, err = cipher.NewGCMWithRandomNonce(block)
	return s.aead, err
}
