package credvault

import (
	"testing"

	"github.com/telagod/safeguard/next/store"
)

func TestIsEphemeralGoogleAccessToken(t *testing.T) {
	if !IsEphemeralGoogleAccessToken("ya29.a0AfH6SMB9xK2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL9oX7pM4nQ8rT3vW6yB1cE5hJ0kD2sF") {
		t.Fatal("ya29. token must be detected as ephemeral")
	}
	if IsEphemeralGoogleAccessToken("AIzaSyABCDEFGHIJKLMNOPQRSTUVWXYZ123456789") {
		t.Fatal("AIza key is not a ya29 token")
	}
	if IsEphemeralGoogleAccessToken("  ya29.abc") != true {
		t.Fatal("whitespace-prefixed ya29 token should be detected")
	}
}

func TestShouldSkipAutoIngest(t *testing.T) {
	cases := []struct {
		name string
		cred *store.Credential
		skip bool
	}{
		{"ya29 token", &store.Credential{Secret: "ya29.a0AfH6SMB9xK2mP7qR4vN8wZ3bY6cT1hJ5fD0sG2aL9oX7pM4nQ8rT3vW6yB1cE5hJ0kD2sF", Provider: "google_oauth"}, true},
		{"broken SA json", &store.Credential{Secret: `{"type":"service_account","client_email":"x@y.iam.gserviceaccount.com"}`, Provider: "gcp_iam"}, true},
		{"unknown placeholder", &store.Credential{Secret: "some_random_opaque_value_1234567890", Provider: "credential", Kind: "credential"}, true},
		{"aistudio key", &store.Credential{Secret: "AIzaSyABCDEFGHIJKLMNOPQRSTUVWXYZ123456789", Provider: "aistudio", Kind: "gemini"}, false},
		{"github pat", &store.Credential{Secret: "ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghij", Provider: "github"}, false},
	}
	for _, tc := range cases {
		if got := ShouldSkipAutoIngest(tc.cred); got != tc.skip {
			t.Errorf("%s: got skip=%v want %v", tc.name, got, tc.skip)
		}
	}
	if !IsAutoSource("sandbox_file") || !IsAutoSource("notes") || IsAutoSource("claim") || IsAutoSource("manual") {
		t.Fatal("IsAutoSource classification mismatch")
	}
}
