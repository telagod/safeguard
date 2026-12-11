package verifier

import (
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"time"
)

// SignAWSSigV4STSHeaders signs an AWS STS GetCallerIdentity GET request using
// AWS Signature Version 4 (HMAC-SHA256) with standard library crypto primitives only.
func SignAWSSigV4STSHeaders(accessKeyID, secretAccessKey, sessionToken string, now time.Time) map[string]string {
	return SignAWSSigV4Request(
		"GET",
		"sts",
		"us-east-1",
		"sts.amazonaws.com",
		"/",
		"Action=GetCallerIdentity&Version=2011-06-15",
		accessKeyID,
		secretAccessKey,
		sessionToken,
		now,
	)
}

// SignAWSSigV4Request signs an arbitrary empty-body AWS request (GET/HEAD) using SigV4.
func SignAWSSigV4Request(method, service, region, host, canonicalURI, canonicalQuery, accessKeyID, secretAccessKey, sessionToken string, now time.Time) map[string]string {
	t := now.UTC()
	amzDate := t.Format("20060102T150405Z")
	dateStamp := t.Format("20060102")
	if method == "" {
		method = "GET"
	}
	if canonicalURI == "" {
		canonicalURI = "/"
	}

	var hdrLines []string
	var signedNames []string
	addHdr := func(k, v string) {
		hdrLines = append(hdrLines, strings.ToLower(k)+":"+strings.TrimSpace(v))
		signedNames = append(signedNames, strings.ToLower(k))
	}
	addHdr("host", host)
	addHdr("x-amz-date", amzDate)
	if strings.TrimSpace(sessionToken) != "" {
		addHdr("x-amz-security-token", sessionToken)
	}
	canonicalHeaders := strings.Join(hdrLines, "\n") + "\n"
	signedHeaders := strings.Join(signedNames, ";")
	payloadHash := sha256Hex("")

	canonicalRequest := strings.Join([]string{
		strings.ToUpper(method),
		canonicalURI,
		canonicalQuery,
		canonicalHeaders,
		signedHeaders,
		payloadHash,
	}, "\n")

	credentialScope := fmt.Sprintf("%s/%s/%s/aws4_request", dateStamp, region, service)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		credentialScope,
		sha256Hex(canonicalRequest),
	}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+secretAccessKey), []byte(dateStamp))
	kRegion := hmacSHA256(kDate, []byte(region))
	kService := hmacSHA256(kRegion, []byte(service))
	kSigning := hmacSHA256(kService, []byte("aws4_request"))
	signature := hex.EncodeToString(hmacSHA256(kSigning, []byte(stringToSign)))

	auth := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		accessKeyID, credentialScope, signedHeaders, signature)

	out := map[string]string{
		"Host":          host,
		"X-Amz-Date":    amzDate,
		"Authorization": auth,
		"Accept":        "application/json",
	}
	if strings.TrimSpace(sessionToken) != "" {
		out["X-Amz-Security-Token"] = strings.TrimSpace(sessionToken)
	}
	return out
}

// GCPServiceAccountAssertion parses a leaked GCP service account JSON key and signs
// an RS256 OAuth2 JWT bearer assertion ready for token_uri exchange.
type GCPServiceAccountAssertion struct {
	JWT         string
	TokenURI    string
	ClientEmail string
	ProjectID   string
}

func BuildGCPServiceAccountJWTAssertion(rawJSON, scope string, now time.Time) (*GCPServiceAccountAssertion, error) {
	var sa struct {
		ClientEmail string `json:"client_email"`
		PrivateKey  string `json:"private_key"`
		TokenURI    string `json:"token_uri"`
		ProjectID   string `json:"project_id"`
	}
	if err := json.Unmarshal([]byte(rawJSON), &sa); err != nil {
		return nil, fmt.Errorf("parse GCP service account JSON: %w", err)
	}
	sa.ClientEmail = strings.TrimSpace(sa.ClientEmail)
	if sa.ClientEmail == "" {
		return nil, errors.New("service account JSON missing client_email")
	}
	if !strings.Contains(sa.PrivateKey, "PRIVATE KEY") {
		return nil, errors.New("service account JSON missing PEM private_key")
	}
	tokenURI := strings.TrimSpace(sa.TokenURI)
	if tokenURI == "" {
		tokenURI = "https://oauth2.googleapis.com/token"
	}
	if strings.TrimSpace(scope) == "" {
		scope = "https://www.googleapis.com/auth/cloud-platform"
	}

	block, _ := pem.Decode([]byte(sa.PrivateKey))
	if block == nil {
		return nil, errors.New("invalid PEM block in GCP private_key")
	}
	keyAny, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		if rsaOld, err2 := x509.ParsePKCS1PrivateKey(block.Bytes); err2 == nil {
			keyAny = rsaOld
		} else {
			return nil, fmt.Errorf("parse RSA private key: %w", err)
		}
	}
	rsaKey, ok := keyAny.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("GCP private_key is not an RSA key")
	}

	iat := now.UTC().Unix()
	headerBytes, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	claimsBytes, _ := json.Marshal(map[string]any{
		"iss":   sa.ClientEmail,
		"scope": scope,
		"aud":   tokenURI,
		"iat":   iat,
		"exp":   iat + 300,
	})
	signingInput := base64.RawURLEncoding.EncodeToString(headerBytes) + "." + base64.RawURLEncoding.EncodeToString(claimsBytes)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, rsaKey, crypto.SHA256, digest[:])
	if err != nil {
		return nil, fmt.Errorf("sign RS256 JWT: %w", err)
	}
	jwt := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
	return &GCPServiceAccountAssertion{
		JWT:         jwt,
		TokenURI:    tokenURI,
		ClientEmail: sa.ClientEmail,
		ProjectID:   strings.TrimSpace(sa.ProjectID),
	}, nil
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(data)
	return mac.Sum(nil)
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// SecretSHA16 returns a stable 16-hex-char fingerprint of a secret without leaking plaintext.
func SecretSHA16(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return ""
	}
	h := sha256Hex(trimmed)
	if len(h) > 16 {
		return h[:16]
	}
	return h
}
