//go:build !windows

package storage

import "errors"

var ErrSecretStorageUnavailable = errors.New("secure secret storage unavailable on this OS")

// SecretStorageAvailable reports whether DPAPI secret sealing is available on this OS.
func SecretStorageAvailable() bool { return false }

// SealSecret refuses to persist secrets in plaintext outside Windows.
func SealSecret(string) (string, error) { return "", ErrSecretStorageUnavailable }

// UnsealSecret refuses to unseal Windows DPAPI secrets outside Windows.
func UnsealSecret(string) (string, error) { return "", ErrSecretStorageUnavailable }
