package security

import (
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
)

var ErrInvalidHost = errors.New("invalid host or origin")
var ErrUnauthorized = errors.New("unauthorized")

// ValidateLocalRequest validates the target and bearer credentials. bindAddress is
// the configured listener, not a host supplied by the remote client.
func ValidateLocalRequest(r *http.Request, bindAddress, token string) error {
	return validateLocalRequest(r, bindAddress, token, false)
}

// ValidateAuthenticatedRequest additionally allows DNS Host values on wildcard
// listeners when a valid bearer is supplied. Callers that resolve wing or policy
// tokens must still enforce their authorization before serving private data.
func ValidateAuthenticatedRequest(r *http.Request, bindAddress, token string) error {
	return validateLocalRequest(r, bindAddress, token, true)
}

func validateLocalRequest(r *http.Request, bindAddress, token string, allowWildcardDNS bool) error {
	bindHost, bindPort, err := net.SplitHostPort(bindAddress)
	if err != nil {
		return ErrInvalidHost
	}
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
		port = ""
	}
	if port != bindPort && !(bindPort == "80" && port == "") {
		return ErrInvalidHost
	}
	normalize := func(s string) string { return strings.ToLower(strings.TrimSuffix(strings.Trim(s, "[]"), ".")) }
	host = normalize(host)
	bindHost = normalize(bindHost)
	if host == "" || strings.ContainsAny(host, "/@\\ ") {
		return ErrInvalidHost
	}
	isLoopback := func(h string) bool {
		if h == "localhost" {
			return true
		}
		ip := net.ParseIP(h)
		return ip != nil && ip.IsLoopback()
	}
	wildcard := bindHost == "" || bindHost == "0.0.0.0" || bindHost == "::"
	if wildcard {
		// DNS names are not authorized by a wildcard listener: this avoids
		// serving a public dashboard under an attacker-controlled origin.
		if host != "localhost" && net.ParseIP(host) == nil && !allowWildcardDNS {
			return ErrInvalidHost
		}
	} else if isLoopback(bindHost) {
		if !isLoopback(host) {
			return ErrInvalidHost
		}
	} else if host != bindHost {
		return ErrInvalidHost
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, e := url.Parse(origin)
		if e != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || !strings.EqualFold(u.Host, r.Host) {
			return ErrInvalidHost
		}
	}
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" || len(got) != len(token) || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
		return ErrUnauthorized
	}
	return nil
}
