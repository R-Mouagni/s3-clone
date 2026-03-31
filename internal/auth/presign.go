package auth

import (
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// IsPresigned returns true when the request uses query-string authentication.
func IsPresigned(r *http.Request) bool {
	return r.URL.Query().Get("X-Amz-Algorithm") != ""
}

// ValidatePresigned checks the query-string AWS Signature V4 on a presigned request.
func ValidatePresigned(r *http.Request, accessKey, secretKey, region string) bool {
	q := r.URL.Query()

	cred := q.Get("X-Amz-Credential")
	datetime := q.Get("X-Amz-Date")
	expiresStr := q.Get("X-Amz-Expires")
	signedHeaders := q.Get("X-Amz-SignedHeaders")
	clientSig := q.Get("X-Amz-Signature")

	if cred == "" || datetime == "" || expiresStr == "" || signedHeaders == "" || clientSig == "" {
		return false
	}

	credParts := strings.Split(cred, "/")
	if len(credParts) != 5 || credParts[0] != accessKey {
		return false
	}
	date := credParts[1]

	t, err := time.Parse("20060102T150405Z", datetime)
	if err != nil {
		return false
	}
	expires, err := strconv.Atoi(expiresStr)
	if err != nil || time.Since(t) > time.Duration(expires)*time.Second {
		return false
	}

	// Canonical query string: all params except X-Amz-Signature, sorted
	filtered := url.Values{}
	for k, v := range q {
		if k != "X-Amz-Signature" {
			filtered[k] = v
		}
	}
	canonicalQS := awsSortedEncode(filtered)

	// Canonical headers
	var canonHeaders strings.Builder
	for _, h := range strings.Split(signedHeaders, ";") {
		var val string
		if h == "host" {
			val = r.Host
		} else {
			val = strings.TrimSpace(r.Header.Get(h))
		}
		canonHeaders.WriteString(h + ":" + val + "\n")
	}

	canonicalURI := r.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}

	canonReq := strings.Join([]string{
		r.Method,
		canonicalURI,
		canonicalQS,
		canonHeaders.String(),
		signedHeaders,
		"UNSIGNED-PAYLOAD",
	}, "\n")

	credScope := strings.Join([]string{date, region, "s3", "aws4_request"}, "/")
	sts := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		datetime,
		credScope,
		hashSHA256(canonReq),
	}, "\n")

	sigKey := derivedKey(secretKey, date, region, "s3")
	expected := hex.EncodeToString(hmacSHA256(sigKey, sts))
	return expected == clientSig
}

// GeneratePresignedURL builds a presigned URL for the given S3 operation.
// method must be "GET" or "PUT".
func GeneratePresignedURL(host, method, bucket, key, accessKey, secretKey, region string, expiresIn int) string {
	now := time.Now().UTC()
	date := now.Format("20060102")
	datetime := now.Format("20060102T150405Z")

	cred := fmt.Sprintf("%s/%s/%s/s3/aws4_request", accessKey, date, region)
	signedHeaders := "host"

	path := "/" + bucket
	if key != "" {
		path += "/" + key
	}

	params := url.Values{}
	params.Set("X-Amz-Algorithm", "AWS4-HMAC-SHA256")
	params.Set("X-Amz-Credential", cred)
	params.Set("X-Amz-Date", datetime)
	params.Set("X-Amz-Expires", strconv.Itoa(expiresIn))
	params.Set("X-Amz-SignedHeaders", signedHeaders)

	canonicalQS := awsSortedEncode(params)

	canonReq := strings.Join([]string{
		method,
		path,
		canonicalQS,
		"host:" + host + "\n",
		signedHeaders,
		"UNSIGNED-PAYLOAD",
	}, "\n")

	credScope := strings.Join([]string{date, region, "s3", "aws4_request"}, "/")
	sts := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		datetime,
		credScope,
		hashSHA256(canonReq),
	}, "\n")

	sigKey := derivedKey(secretKey, date, region, "s3")
	sig := hex.EncodeToString(hmacSHA256(sigKey, sts))

	params.Set("X-Amz-Signature", sig)
	return fmt.Sprintf("http://%s%s?%s", host, path, awsSortedEncode(params))
}

// awsSortedEncode encodes url.Values with keys sorted and RFC 3986 percent-encoding.
func awsSortedEncode(v url.Values) string {
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var parts []string
	for _, k := range keys {
		for _, val := range v[k] {
			parts = append(parts, awsEscape(k)+"="+awsEscape(val))
		}
	}
	return strings.Join(parts, "&")
}

// awsEscape is defined in sigv4.go (shared within package auth)
