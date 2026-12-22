package twitch

import (
	"golang.org/x/oauth2"
	"testing"
)

func TestWindowsSessionRoundTrip(t *testing.T) {
	token := &oauth2.Token{AccessToken: "access", RefreshToken: "refresh"}
	encoded, err := seal(token)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := unseal(encoded)
	if err != nil || decoded.AccessToken != token.AccessToken || decoded.RefreshToken != token.RefreshToken {
		t.Fatalf("failed to restore Windows session: %v", err)
	}
}
