//go:build windows

package storage

import (
	"encoding/base64"
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

var ErrSecretStorageUnavailable = errors.New("secure secret storage unavailable on this OS")

// SecretStorageAvailable reports whether DPAPI secret sealing is available on this OS.
func SecretStorageAvailable() bool { return true }

// SealSecret protects plaintext with Windows DPAPI bound to the current OS user.
func SealSecret(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	data := []byte(plaintext)
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	if err := windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return "", err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	sealed := append([]byte(nil), unsafe.Slice(out.Data, out.Size)...)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// UnsealSecret decrypts a value previously sealed by SealSecret on this Windows account.
func UnsealSecret(sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	data, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		return "", err
	}
	if len(data) == 0 {
		return "", errors.New("empty sealed secret")
	}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return "", err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	plain := append([]byte(nil), unsafe.Slice(out.Data, out.Size)...)
	return string(plain), nil
}
