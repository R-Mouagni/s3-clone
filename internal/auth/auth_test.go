package auth

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const (
	testAK     = "minioadmin"
	testSK     = "supersecret"
	testRegion = "us-east-1"
	testHost   = "localhost:9000"
)

// ── Presigned URL ─────────────────────────────────────────────────────────────

func TestPresignRoundTripGET(t *testing.T) {
	u := GeneratePresignedURL(testHost, "GET", "bucket", "key.txt", testAK, testSK, testRegion, 3600)
	req := presignReq(t, "GET", u)
	if !IsPresigned(req) {
		t.Fatal("IsPresigned should return true")
	}
	if !ValidatePresigned(req, testAK, testSK, testRegion) {
		t.Fatal("ValidatePresigned should return true for a freshly generated URL")
	}
}

func TestPresignRoundTripPUT(t *testing.T) {
	u := GeneratePresignedURL(testHost, "PUT", "mybucket", "uploads/file.bin", testAK, testSK, testRegion, 300)
	req := presignReq(t, "PUT", u)
	if !ValidatePresigned(req, testAK, testSK, testRegion) {
		t.Fatal("ValidatePresigned PUT should return true")
	}
}

func TestPresignWrongSecret(t *testing.T) {
	u := GeneratePresignedURL(testHost, "GET", "b", "k", testAK, testSK, testRegion, 3600)
	req := presignReq(t, "GET", u)
	if ValidatePresigned(req, testAK, "wrongsecret", testRegion) {
		t.Fatal("should reject wrong secret")
	}
}

func TestPresignWrongAccessKey(t *testing.T) {
	u := GeneratePresignedURL(testHost, "GET", "b", "k", testAK, testSK, testRegion, 3600)
	req := presignReq(t, "GET", u)
	if ValidatePresigned(req, "wrongkey", testSK, testRegion) {
		t.Fatal("should reject wrong access key")
	}
}

func TestPresignExpired(t *testing.T) {
	u := GeneratePresignedURL(testHost, "GET", "b", "k", testAK, testSK, testRegion, 1)

	// Replace X-Amz-Date with a timestamp 10 seconds in the past
	past := time.Now().UTC().Add(-10 * time.Second).Format("20060102T150405Z")
	u = strings.ReplaceAll(u, "X-Amz-Date="+queryVal(u, "X-Amz-Date"), "X-Amz-Date="+past)

	req := presignReq(t, "GET", u)
	if ValidatePresigned(req, testAK, testSK, testRegion) {
		t.Fatal("should reject expired URL")
	}
}

func TestPresignMissingParams(t *testing.T) {
	req := httptest.NewRequest("GET", "http://"+testHost+"/b/k", nil)
	if IsPresigned(req) {
		t.Fatal("should not be presigned without params")
	}
	if ValidatePresigned(req, testAK, testSK, testRegion) {
		t.Fatal("should reject non-presigned request")
	}
}

// ── SigV4 header auth ─────────────────────────────────────────────────────────

func TestValidateCorrect(t *testing.T) {
	req := buildSignedRequest(t, "GET", "/testbucket/key.txt", testAK, testSK, testRegion)
	if !Validate(req, testAK, testSK, testRegion) {
		t.Fatal("Validate should accept a correctly signed request")
	}
}

func TestValidateMissingAuth(t *testing.T) {
	req := httptest.NewRequest("GET", "http://"+testHost+"/b/k", nil)
	if Validate(req, testAK, testSK, testRegion) {
		t.Fatal("should reject request with no Authorization header")
	}
}

func TestValidateWrongSecret(t *testing.T) {
	req := buildSignedRequest(t, "GET", "/b/k", testAK, "badsecret", testRegion)
	if Validate(req, testAK, testSK, testRegion) {
		t.Fatal("should reject request signed with wrong secret")
	}
}

func TestValidateWrongAccessKey(t *testing.T) {
	req := buildSignedRequest(t, "GET", "/b/k", "badkey", testSK, testRegion)
	// validate with correct ak — credential won't match
	if Validate(req, testAK, testSK, testRegion) {
		t.Fatal("should reject request with wrong access key in credential")
	}
}

// ── Helpers ───────────────────────────────────────────────────────────────────

// presignReq builds an *http.Request from a presigned URL string.
func presignReq(t *testing.T, method, rawURL string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(method, rawURL, nil)
	req.Host = testHost
	return req
}

// queryVal extracts a named query param value from a raw URL string.
func queryVal(rawURL, key string) string {
	for _, part := range strings.Split(rawURL, "&") {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) == 2 && kv[0] == key {
			return kv[1]
		}
		// handle first param after ?
		if strings.Contains(part, "?") {
			sub := strings.SplitN(part, "?", 2)[1]
			kv = strings.SplitN(sub, "=", 2)
			if len(kv) == 2 && kv[0] == key {
				return kv[1]
			}
		}
	}
	return ""
}

// buildSignedRequest creates an *http.Request signed with AWS Signature V4 header auth.
// It uses the unexported helpers (derivedKey, hmacSHA256, hashSHA256) since
// this test file is in package auth.
func buildSignedRequest(t *testing.T, method, path, ak, sk, region string) *http.Request {
	t.Helper()

	now := time.Now().UTC()
	date := now.Format("20060102")
	datetime := now.Format("20060102T150405Z")
	bodyHash := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" // empty body

	req := httptest.NewRequest(method, "http://"+testHost+path, nil)
	req.Host = testHost
	req.Header.Set("x-amz-date", datetime)
	req.Header.Set("x-amz-content-sha256", bodyHash)

	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalHeaders := fmt.Sprintf("host:%s\nx-amz-content-sha256:%s\nx-amz-date:%s\n", testHost, bodyHash, datetime)

	canonReq := strings.Join([]string{
		method,
		path,
		"", // no query string
		canonicalHeaders,
		signedHeaders,
		bodyHash,
	}, "\n")

	credScope := strings.Join([]string{date, region, "s3", "aws4_request"}, "/")
	sts := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		datetime,
		credScope,
		hashSHA256(canonReq),
	}, "\n")

	sigKey := derivedKey(sk, date, region, "s3")
	sig := fmt.Sprintf("%x", hmacSHA256(sigKey, sts))

	authHeader := fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		ak, credScope, signedHeaders, sig,
	)
	req.Header.Set("Authorization", authHeader)
	return req
}
