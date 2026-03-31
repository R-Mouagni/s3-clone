package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
)

// Validate checks AWS Signature V4 on the request.
func Validate(r *http.Request, accessKey, secretKey, region string) bool {
	authHeader := r.Header.Get("Authorization")
	if authHeader == "" {
		return false
	}
	if !strings.HasPrefix(authHeader, "AWS4-HMAC-SHA256 ") {
		return false
	}

	parts := parseAuthHeader(authHeader)
	if parts == nil {
		return false
	}

	credParts := strings.Split(parts["Credential"], "/")
	if len(credParts) != 5 || credParts[0] != accessKey {
		return false
	}

	date := credParts[1]
	signedHeaders := strings.Split(parts["SignedHeaders"], ";")
	clientSig := parts["Signature"]

	canonicalHeaders := buildCanonicalHeaders(r, signedHeaders)
	signedHeadersStr := strings.Join(signedHeaders, ";")

	bodyHash := r.Header.Get("x-amz-content-sha256")
	if bodyHash == "" {
		bodyHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	}

	canonicalURI := canonicalURIPath(r.URL.EscapedPath())
	canonicalQS := buildCanonicalQueryString(r)

	canonicalRequest := strings.Join([]string{
		r.Method,
		canonicalURI,
		canonicalQS,
		canonicalHeaders,
		signedHeadersStr,
		bodyHash,
	}, "\n")

	datetime := r.Header.Get("x-amz-date")
	credScope := strings.Join([]string{date, region, "s3", "aws4_request"}, "/")
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		datetime,
		credScope,
		hashSHA256(canonicalRequest),
	}, "\n")

	signingKey := derivedKey(secretKey, date, region, "s3")
	expectedSig := hex.EncodeToString(hmacSHA256(signingKey, stringToSign))

	ok := hmac.Equal([]byte(clientSig), []byte(expectedSig))

	if !ok && os.Getenv("DEBUG_AUTH") == "true" {
		slog.Warn("sigv4 mismatch",
			"method", r.Method,
			"uri", canonicalURI,
			"signed_headers", signedHeadersStr,
			"canonical_headers", canonicalHeaders,
			"body_hash", bodyHash,
			"canonical_qs", canonicalQS,
			"canonical_request", canonicalRequest,
			"string_to_sign", stringToSign,
			"expected", expectedSig,
			"got", clientSig,
		)
	}

	return ok
}

func parseAuthHeader(h string) map[string]string {
	h = strings.TrimPrefix(h, "AWS4-HMAC-SHA256 ")
	result := map[string]string{}
	for _, part := range strings.Split(h, ", ") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) == 2 {
			result[strings.TrimSpace(kv[0])] = strings.TrimSpace(kv[1])
		}
	}
	return result
}

func buildCanonicalHeaders(r *http.Request, signedHeaders []string) string {
	var sb strings.Builder
	for _, h := range signedHeaders {
		var val string
		switch h {
		case "host":
			val = r.Host
			if val == "" {
				val = r.Header.Get("Host")
			}
		case "content-length":
			// Go stores Content-Length in r.ContentLength, not r.Header
			if r.ContentLength >= 0 {
				val = strconv.FormatInt(r.ContentLength, 10)
			}
		default:
			// Collapse multiple whitespace (SigV4 spec requirement)
			val = strings.Join(strings.Fields(strings.TrimSpace(r.Header.Get(h))), " ")
		}
		sb.WriteString(h)
		sb.WriteByte(':')
		sb.WriteString(val)
		sb.WriteByte('\n')
	}
	return sb.String()
}

func buildCanonicalQueryString(r *http.Request) string {
	params := r.URL.Query()
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var parts []string
	for _, k := range keys {
		vals := params[k]
		sort.Strings(vals)
		for _, v := range vals {
			// BUG FIX: use awsEscape (not escape) — escape() was uppercasing param names
			parts = append(parts, awsEscape(k)+"="+awsEscape(v))
		}
	}
	return strings.Join(parts, "&")
}

// canonicalURIPath re-encodes the URI path following AWS SigV4 rules:
// only unreserved characters remain unencoded; slashes are preserved as separators.
func canonicalURIPath(path string) string {
	if path == "" {
		return "/"
	}
	segments := strings.Split(path, "/")
	for i, s := range segments {
		decoded, err := url.PathUnescape(s)
		if err != nil {
			decoded = s
		}
		segments[i] = awsEscape(decoded)
	}
	return strings.Join(segments, "/")
}

// ── Shared helpers ────────────────────────────────────────────────────────────

func isUnreserved(c byte) bool {
	return (c >= 'A' && c <= 'Z') ||
		(c >= 'a' && c <= 'z') ||
		(c >= '0' && c <= '9') ||
		c == '-' || c == '_' || c == '.' || c == '~'
}

func awsEscape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if isUnreserved(c) {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func derivedKey(secretKey, date, region, service string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+secretKey), date)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, service)
	return hmacSHA256(kService, "aws4_request")
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func hashSHA256(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
