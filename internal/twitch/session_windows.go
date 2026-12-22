package twitch

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"unsafe"

	"golang.org/x/oauth2"
	"golang.org/x/sys/windows"
)

// DPAPI binds the saved token to the current Windows user.
func dpapi(data []byte, protect bool) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("empty Twitch session")
	}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	var err error
	if protect {
		err = windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}

func seal(token *oauth2.Token) (string, error) {
	data, err := json.Marshal(token)
	if err != nil {
		return "", err
	}
	data, err = dpapi(data, true)
	return base64.StdEncoding.EncodeToString(data), err
}

func unseal(s string) (*oauth2.Token, error) {
	data, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}
	data, err = dpapi(data, false)
	if err != nil {
		return nil, err
	}
	var token oauth2.Token
	if err = json.Unmarshal(data, &token); err != nil {
		return nil, err
	}
	return &token, nil
}
