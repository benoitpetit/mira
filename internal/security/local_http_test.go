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
func TestValidateLocalRequestLoopbackAliasesAndWildcard(t *testing.T) {
	for _, bind := range []string{"localhost:3001", "127.0.0.1:3001", "[::1]:3001", ":3001", "0.0.0.0:3001", "[::]:3001"} {
		for _, host := range []string{"localhost:3001", "127.0.0.1:3001", "[::1]:3001"} {
			r := httptest.NewRequest("GET", "http://"+host+"/", nil)
			r.Header.Set("Authorization", "Bearer secret")
			if err := ValidateLocalRequest(r, bind, "secret"); err != nil {
				t.Errorf("bind %q host %q: %v", bind, host, err)
			}
		}
		r := httptest.NewRequest("GET", "http://evil.example:3001/", nil)
		r.Header.Set("Origin", "http://evil.example:3001")
		r.Header.Set("Authorization", "Bearer secret")
		if err := ValidateLocalRequest(r, bind, "secret"); err != ErrInvalidHost {
			t.Errorf("bind %q allowed attacker host: %v", bind, err)
		}
	}
}
func TestAuthenticatedWildcardDNSRequiresTokenAndMatchingOrigin(t *testing.T) {
	for _, tc := range []struct {
		origin, token string
		want          error
	}{
		{"http://mira.example:3001", "secret", nil},
		{"http://evil.example:3001", "secret", ErrInvalidHost},
		{"http://mira.example:3001", "wrong", ErrUnauthorized},
		{"http://mira.example:3001", "", ErrUnauthorized},
	} {
		req := httptest.NewRequest("GET", "http://mira.example:3001/", nil)
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if tc.token != "" {
			req.Header.Set("Authorization", "Bearer "+tc.token)
		}
		if err := ValidateAuthenticatedRequest(req, ":3001", "secret"); err != tc.want {
			t.Errorf("origin %q token %q: got %v want %v", tc.origin, tc.token, err, tc.want)
		}
	}
}
