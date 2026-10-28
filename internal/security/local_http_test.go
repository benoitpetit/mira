package security

import (
	"net/http/httptest"
	"testing"
)

func TestValidateLocalRequest(t *testing.T) {
	for _, tc := range []struct {
		name, host, origin, token string
		want                      error
	}{
		{"native", "localhost:3001", "", "secret", nil},
		{"same origin", "localhost:3001", "http://localhost:3001", "secret", nil},
		{"host rebinding", "attacker.example:3001", "", "secret", ErrInvalidHost},
		{"port mismatch", "localhost:3002", "", "secret", ErrInvalidHost},
		{"origin mismatch", "localhost:3001", "http://attacker.example", "secret", ErrInvalidHost},
		{"missing", "localhost:3001", "", "", ErrUnauthorized},
		{"wrong", "localhost:3001", "", "wrong", ErrUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "http://"+tc.host+"/", nil)
			if tc.token != "" {
				r.Header.Set("Authorization", "Bearer "+tc.token)
			}
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			if err := ValidateLocalRequest(r, "localhost:3001", "secret"); err != tc.want {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}
