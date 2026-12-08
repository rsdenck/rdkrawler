// Package urlx provides URL normalization, resolution and scope helpers used
// by the crawler to discover and deduplicate links.
package urlx

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// trackingParams are query parameters removed during normalization because
// they do not change the addressed resource, only analytics attribution.
var trackingParams = map[string]bool{
	"fbclid":       true,
	"gclid":        true,
	"gclsrc":       true,
	"dclid":        true,
	"msclkid":      true,
	"igshid":       true,
	"mc_cid":       true,
	"mc_eid":       true,
	"_ga":          true,
	"_gl":          true,
	"yclid":        true,
	"twclid":       true,
	"wickedid":     true,
	"oly_enc_id":   true,
	"oly_anon_id":  true,
	"vero_id":      true,
	"mkt_tok":      true,
	"trk":          true,
	"trkCampaign":  true,
	"sc_cid":       true,
	"ref_src":      true,
	"ref_url":      true,
	"spm":          true,
	"scm":          true,
	"share_id":     true,
	"share_source": true,
}

var trackingPrefixes = []string{"utm_", "hsa_", "pk_", "piwik_"}

// Normalize canonicalizes raw into a stable form suitable for deduplication.
// It lowercases the scheme and host, removes default ports, credentials,
// fragments and tracking parameters, collapses duplicate path separators and
// resolves dot segments.
func Normalize(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("empty url")
	}

	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		fallback, fallbackErr := url.Parse("https://" + strings.TrimPrefix(raw, "//"))
		if fallbackErr != nil {
			return "", fmt.Errorf("parse %q: %w", raw, err)
		}
		u = fallback
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("unsupported scheme %q (only http and https are crawlable)", u.Scheme)
	}

	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return "", fmt.Errorf("url %q has no host", raw)
	}

	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}

	u.Scheme = scheme
	u.User = nil
	u.Fragment = ""
	u.RawFragment = ""

	switch {
	case port != "":
		u.Host = net.JoinHostPort(host, port)
	case strings.Contains(host, ":"):
		u.Host = "[" + host + "]"
	default:
		u.Host = host
	}

	p := u.Path
	if p == "" {
		p = "/"
	}
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	trailingSlash := strings.HasSuffix(p, "/") && p != "/"
	p = path.Clean(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if trailingSlash && p != "/" {
		p += "/"
	}
	u.Path = p
	u.RawPath = ""

	if u.RawQuery != "" {
		query := u.Query()
		for key := range query {
			lower := strings.ToLower(key)
			if trackingParams[lower] || hasTrackingPrefix(lower) {
				query.Del(key)
			}
		}
		u.RawQuery = query.Encode()
	}

	return u.String(), nil
}

func hasTrackingPrefix(key string) bool {
	for _, prefix := range trackingPrefixes {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// Key returns a stable fingerprint (SHA-256 hex) for a normalized URL.
func Key(normalized string) string {
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

// Resolve resolves ref against base and returns its normalized form. Empty
// references and non-HTTP(S) schemes are rejected.
func Resolve(base, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", errors.New("empty reference")
	}

	b, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("parse base %q: %w", base, err)
	}
	r, err := url.Parse(ref)
	if err != nil {
		return "", fmt.Errorf("parse reference %q: %w", ref, err)
	}
	if r.Scheme != "" {
		switch strings.ToLower(r.Scheme) {
		case "http", "https":
		default:
			return "", fmt.Errorf("unsupported scheme %q", r.Scheme)
		}
	}

	return Normalize(b.ResolveReference(r).String())
}

// Host returns the lowercase hostname of raw, ignoring any parse error.
func Host(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
}

// RegistrableDomain returns the eTLD+1 for host (for example "example.co.uk").
// IP addresses and single-label hosts are returned unchanged.
func RegistrableDomain(host string) string {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if host == "" {
		return ""
	}
	if net.ParseIP(host) != nil || !strings.Contains(host, ".") {
		return host
	}
	domain, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		return host
	}
	return domain
}

// InScope reports whether candidate belongs to the crawl scope rooted at root.
// When includeSubdomains is true the whole registrable domain is in scope,
// otherwise the host must match exactly. root may be a hostname or a full URL.
func InScope(candidate, root string, includeSubdomains bool) bool {
	candidateHost := Host(candidate)
	if candidateHost == "" {
		return false
	}
	rootHost := Host(root)
	if rootHost == "" {
		rootHost = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(root), "."))
	}
	if rootHost == "" {
		return false
	}
	if includeSubdomains {
		return RegistrableDomain(candidateHost) == RegistrableDomain(rootHost)
	}
	return candidateHost == rootHost
}
