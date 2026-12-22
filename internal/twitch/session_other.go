//go:build !windows

package twitch

import (
	"errors"
	"golang.org/x/oauth2"
)

// Outside Windows the session stays in memory.
func seal(*oauth2.Token) (string, error)   { return "", nil }
func unseal(string) (*oauth2.Token, error) { return nil, errors.New("Windows session unavailable") }
