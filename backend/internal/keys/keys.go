// Package keys has the key that signs the logins: Ed25519, made on the first start and kept in DATA_DIR (it survives
// updates, and with it every login). Apps check logins with its public half (the JWKS at /api/keys), so no secret is
// shared with them.
package keys

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// File is the key's name in the data folder.
const File = "signing-key.pem"

// unfinished is how the names of the files begin in which create writes a new key.
const unfinished = "." + File + "-"

// Key is the signing key.
type Key struct {
	Private ed25519.PrivateKey
	// ID is the tokens' kid: the public key's SHA-256, so a new key gets a new id.
	ID string
}

// Load reads the key in dir, and makes it when there is none. A file that holds no usable key is an error and stays as
// it is: a new key would end every login, and the old one may still be saved. The errors never show the file's content.
func Load(dir string) (*Key, error) {
	path := filepath.Join(dir, File)
	content, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := create(path); err != nil {
			return nil, fmt.Errorf("making the signing key %s: %w", path, err)
		}
		// Read back rather than kept: another start may have been first
		content, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, fmt.Errorf("reading the signing key: %w", err)
	}
	private, err := decode(content)
	if err != nil {
		return nil, fmt.Errorf("the signing key %s can't be used: %w", path, err)
	}
	removeLeftovers(dir)
	id := sha256.Sum256(public(private))
	return &Key{Private: private, ID: b64(id[:])[:16]}, nil
}

// JWKS is the public key as a JSON Web Key Set (RFC 8037: OKP, Ed25519).
func (k *Key) JWKS() map[string]any {
	return map[string]any{"keys": []map[string]any{{
		"kty": "OKP",
		"crv": "Ed25519",
		"x":   b64(public(k.Private)),
		"kid": k.ID,
		"alg": "EdDSA",
		"use": "sig",
	}}}
}

func public(private ed25519.PrivateKey) ed25519.PublicKey {
	return private.Public().(ed25519.PublicKey)
}

func b64(data []byte) string { return base64.RawURLEncoding.EncodeToString(data) }

func decode(content []byte) (ed25519.PrivateKey, error) {
	block, _ := pem.Decode(content)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, errors.New("no PEM private key in it")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	private, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("not an Ed25519 key but %T", key)
	}
	return private, nil
}

func encode(private ed25519.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// create puts a new key at path, unless there is a file by then. It is written as a whole beside it first and then
// linked to its name, so a start that is cut off never leaves half a key.
func create(path string) error {
	_, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		return err
	}
	content, err := encode(private)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// CreateTemp's files are 0600: only the backend's user may read the key
	tmp, err := os.CreateTemp(dir, unfinished)
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(content); err == nil {
		err = tmp.Sync()
	}
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	// Unlike a rename, a link never replaces a file. Whatever kept it from being made, a key that is there by now is
	// another start's, which may also have removed the file written here (removeLeftovers)
	if err := os.Link(tmp.Name(), path); err != nil {
		if _, there := os.Lstat(path); there != nil {
			return err
		}
	}
	return syncDir(dir)
}

// removeLeftovers removes what starts left that were killed while they made the key: files with a private key nobody
// uses. It is for when the key is there, so another start that is still making one doesn't need its file either.
func removeLeftovers(dir string) {
	files, err := os.ReadDir(dir)
	for _, file := range files {
		if strings.HasPrefix(file.Name(), unfinished) {
			if failed := os.Remove(filepath.Join(dir, file.Name())); !errors.Is(failed, os.ErrNotExist) {
				err = errors.Join(err, failed)
			}
		}
	}
	if err != nil {
		slog.Warn("What a killed start left of a signing key can't be removed", "error", err)
	}
}

// syncDir makes the names in the folder last through a power cut.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
