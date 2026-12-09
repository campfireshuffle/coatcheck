package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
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

// mu guards dir and aead only; no Keychain or file I/O happens under it
// except creating the key once, so one slow read never holds up another.
var (
	mu   sync.Mutex
	dir  string // empty: sessions are Keychain items
	aead cipher.AEAD
)

var fileName = regexp.MustCompile(`^[0-9a-f]{32}$`)

// UseFiles keeps sessions as encrypted files in dir from now on. A session
// still stored as a Keychain item moves to a file the next time it is read.
func UseFiles(sessions string) error {
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		return err
	}
	mu.Lock()
	defer mu.Unlock()
	dir, aead = sessions, nil
	return nil
}

func filesDir() string {
	mu.Lock()
	defer mu.Unlock()
	return dir
}

func get(key string) (string, error) {
	dir := filesDir()
	if dir == "" {
		return keyring.Get(service, key)
	}
	path, err := filePath(dir, key)
	if err != nil {
		return "", err
	}
	sealed, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return migrate(dir, key)
	}
	if err != nil {
		return "", err
	}
	a, err := cipherFor()
	if err != nil {
		return "", err
	}
	size := a.NonceSize()
	if len(sealed) < size {
		return "", errors.New("stored session is damaged")
	}
	plain, err := a.Open(nil, sealed[:size], sealed[size:], []byte(key))
	if err != nil {
		return "", errors.New("stored session is damaged")
	}
	return string(plain), nil
}

func set(key, value string) error {
	dir := filesDir()
	if dir == "" {
		return keyring.Set(service, key, value)
	}
	return write(dir, key, value)
}

func remove(key string) error {
	dir := filesDir()
	if dir == "" {
		return keyring.Delete(service, key)
	}
	path, err := filePath(dir, key)
	if err != nil {
		return err
	}
	fileErr := os.Remove(path)
	itemErr := keyring.Delete(service, key)
	if errors.Is(fileErr, fs.ErrNotExist) {
		return itemErr
	}
	return fileErr
}

// migrate moves a session saved as a Keychain item into a file.
func migrate(dir, key string) (string, error) {
	value, err := keyring.Get(service, key)
	if err != nil {
		return "", err
	}
	if err := write(dir, key, value); err != nil {
		return "", err
	}
	keyring.Delete(service, key)
	return value, nil
}

func write(dir, key, value string) error {
	path, err := filePath(dir, key)
	if err != nil {
		return err
	}
	a, err := cipherFor()
	if err != nil {
		return err
	}
	nonce := make([]byte, a.NonceSize())
	rand.Read(nonce)
	sealed := a.Seal(nonce, nonce, []byte(value), []byte(key))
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

func filePath(dir, key string) (string, error) {
	if !fileName.MatchString(key) {
		return "", fmt.Errorf("session name %q is not a session ID", key)
	}
	return filepath.Join(dir, key), nil
}

// cipherFor returns the files' cipher, creating the Keychain key on first use.
func cipherFor() (cipher.AEAD, error) {
	mu.Lock()
	defer mu.Unlock()
	if aead != nil {
		return aead, nil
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
	aead = a
	return aead, nil
}
