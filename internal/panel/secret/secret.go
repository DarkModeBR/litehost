// Package secret encrypts small secrets (bot env vars) at rest.
package secret

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/crypto/nacl/secretbox"
)

const nonceSize = 24

// Box seals and opens values with a 32-byte key.
type Box struct{ key [32]byte }

// LoadOrCreateKey reads the key at path, or creates 32 random bytes (mode 0600).
func LoadOrCreateKey(path string) (*Box, error) {
	b := &Box{}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if len(data) != 32 {
			return nil, fmt.Errorf("chave secreta inválida em %s: esperado 32 bytes, achou %d", path, len(data))
		}
		copy(b.key[:], data)
		return b, nil
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	if _, err := io.ReadFull(rand.Reader, b.key[:]); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	if _, err := f.Write(b.key[:]); err != nil {
		f.Close()
		os.Remove(path)
		return nil, err
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return nil, err
	}
	return b, nil
}

// Seal returns nonce(24) || secretbox(plain).
func (b *Box) Seal(plain []byte) []byte {
	var nonce [nonceSize]byte
	if _, err := io.ReadFull(rand.Reader, nonce[:]); err != nil {
		panic(err)
	}
	return secretbox.Seal(nonce[:], plain, &nonce, &b.key)
}

// Open reverses Seal; it fails on short input or authentication failure.
func (b *Box) Open(sealed []byte) ([]byte, error) {
	if len(sealed) < nonceSize+secretbox.Overhead {
		return nil, errors.New("dado cifrado curto demais")
	}
	var nonce [nonceSize]byte
	copy(nonce[:], sealed[:nonceSize])
	out, ok := secretbox.Open(nil, sealed[nonceSize:], &nonce, &b.key)
	if !ok {
		return nil, errors.New("falha ao decifrar (chave errada ou dado corrompido)")
	}
	return out, nil
}
