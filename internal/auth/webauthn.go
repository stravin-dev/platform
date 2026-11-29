package auth

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/asn1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
)

// WebAuthnConfig configures Relying Party identity for Passkey ceremonies.
type WebAuthnConfig struct {
	RPID     string
	RPOrigin string
}

// WebAuthnVerifier verifies W3C WebAuthn registration and assertion payloads.
type WebAuthnVerifier struct {
	rpID     string
	rpOrigin string
	rpIDHash [32]byte
}

// NewWebAuthnVerifier constructs a WebAuthnVerifier for the given RP ID and origin.
func NewWebAuthnVerifier(cfg WebAuthnConfig) *WebAuthnVerifier {
	rpID := strings.TrimSpace(cfg.RPID)
	if rpID == "" {
		rpID = "localhost"
	}
	origin := strings.TrimSpace(cfg.RPOrigin)
	if origin == "" {
		origin = "http://" + rpID
	}
	return &WebAuthnVerifier{
		rpID:     rpID,
		rpOrigin: origin,
		rpIDHash: sha256.Sum256([]byte(rpID)),
	}
}

// RPID returns the configured Relying Party identifier.
func (v *WebAuthnVerifier) RPID() string { return v.rpID }

// RPOrigin returns the configured Relying Party origin.
func (v *WebAuthnVerifier) RPOrigin() string { return v.rpOrigin }

// NewChallenge generates a 32-byte base64url-encoded WebAuthn challenge.
func NewChallenge() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate webauthn challenge: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// RegistrationPayload carries the client's WebAuthn navigator.credentials.create() response.
type RegistrationPayload struct {
	ClientDataJSON    string `json:"client_data_json"`   // base64url-encoded JSON
	AttestationObject string `json:"attestation_object"` // base64url-encoded CBOR
	Name              string `json:"name,omitempty"`
}

// VerifiedRegistration holds the verified credential extracted from attestationObject.
type VerifiedRegistration struct {
	CredentialID  string
	PublicKeyCOSE []byte
	SignCount     uint32
}

// AssertionPayload carries the client's WebAuthn navigator.credentials.get() response.
type AssertionPayload struct {
	CredentialID      string `json:"credential_id"`      // base64url-encoded credential ID
	ClientDataJSON    string `json:"client_data_json"`   // base64url-encoded JSON
	AuthenticatorData string `json:"authenticator_data"` // base64url-encoded bytes
	Signature         string `json:"signature"`          // base64url-encoded signature bytes
}

type webAuthnClientData struct {
	Type      string `json:"type"`
	Challenge string `json:"challenge"`
	Origin    string `json:"origin"`
}

// VerifyRegistration validates a WebAuthn registration ceremony response.
func (v *WebAuthnVerifier) VerifyRegistration(expectedChallenge string, payload RegistrationPayload) (VerifiedRegistration, error) {
	if _, err := v.verifyClientData(payload.ClientDataJSON, "webauthn.create", expectedChallenge); err != nil {
		return VerifiedRegistration{}, err
	}

	attBytes, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(payload.AttestationObject))
	if err != nil {
		return VerifiedRegistration{}, fmt.Errorf("%w: decode attestation_object: %w", ErrInvalidInput, err)
	}
	attObj, _, err := decodeCBORValue(attBytes, 0, 0)
	if err != nil {
		return VerifiedRegistration{}, fmt.Errorf("%w: decode attestation cbor: %w", ErrInvalidInput, err)
	}
	attMap, ok := attObj.(map[any]any)
	if !ok {
		return VerifiedRegistration{}, fmt.Errorf("%w: attestation_object must be a CBOR map", ErrInvalidInput)
	}

	authDataRaw, ok := attMap["authData"].([]byte)
	if !ok {
		return VerifiedRegistration{}, fmt.Errorf("%w: attestation_object missing authData", ErrInvalidInput)
	}

	authData, err := v.parseAuthenticatorData(authDataRaw, true)
	if err != nil {
		return VerifiedRegistration{}, err
	}
	if _, _, err := parseCOSEPublicKey(authData.cosePublicKey); err != nil {
		return VerifiedRegistration{}, fmt.Errorf("%w: invalid credential public key: %w", ErrInvalidInput, err)
	}

	return VerifiedRegistration{
		CredentialID:  base64.RawURLEncoding.EncodeToString(authData.credentialID),
		PublicKeyCOSE: authData.cosePublicKey,
		SignCount:     authData.signCount,
	}, nil
}

// VerifyAssertion validates a WebAuthn login assertion against a stored credential
// and returns the updated signature counter.
func (v *WebAuthnVerifier) VerifyAssertion(
	expectedChallenge string,
	cred PasskeyCredential,
	payload AssertionPayload,
) (uint32, error) {
	clientDataRaw, err := v.verifyClientData(payload.ClientDataJSON, "webauthn.get", expectedChallenge)
	if err != nil {
		return 0, err
	}

	authDataRaw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(payload.AuthenticatorData))
	if err != nil {
		return 0, fmt.Errorf("%w: decode authenticator_data: %w", ErrInvalidInput, err)
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(payload.Signature))
	if err != nil || len(sigBytes) == 0 {
		return 0, fmt.Errorf("%w: decode signature", ErrInvalidInput)
	}

	authData, err := v.parseAuthenticatorData(authDataRaw, false)
	if err != nil {
		return 0, err
	}
	// Monotonic signCount check detects cloned authenticators when non-zero counters are in use.
	if (cred.SignCount > 0 || authData.signCount > 0) && authData.signCount <= cred.SignCount {
		return 0, fmt.Errorf("%w: authenticator sign_count did not advance", ErrUnauthorized)
	}

	pubKey, alg, err := parseCOSEPublicKey(cred.PublicKeyCOSE)
	if err != nil {
		return 0, fmt.Errorf("%w: stored cose public key: %w", ErrUnauthorized, err)
	}

	clientDataHash := sha256.Sum256(clientDataRaw)
	signedData := make([]byte, 0, len(authDataRaw)+len(clientDataHash))
	signedData = append(signedData, authDataRaw...)
	signedData = append(signedData, clientDataHash[:]...)

	if !verifyWebAuthnSignature(pubKey, alg, signedData, sigBytes) {
		return 0, fmt.Errorf("%w: invalid webauthn assertion signature", ErrUnauthorized)
	}

	return authData.signCount, nil
}

func (v *WebAuthnVerifier) verifyClientData(encoded, expectedType, expectedChallenge string) ([]byte, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return nil, fmt.Errorf("%w: decode client_data_json: %w", ErrInvalidInput, err)
	}
	var cd webAuthnClientData
	if err := json.Unmarshal(raw, &cd); err != nil {
		return nil, fmt.Errorf("%w: parse client_data_json: %w", ErrInvalidInput, err)
	}
	if cd.Type != expectedType {
		return nil, fmt.Errorf("%w: unexpected clientData type %q", ErrUnauthorized, cd.Type)
	}
	if subtle.ConstantTimeCompare([]byte(cd.Challenge), []byte(expectedChallenge)) != 1 {
		return nil, fmt.Errorf("%w: webauthn challenge mismatch", ErrUnauthorized)
	}
	if subtle.ConstantTimeCompare([]byte(cd.Origin), []byte(v.rpOrigin)) != 1 {
		return nil, fmt.Errorf("%w: webauthn origin mismatch", ErrUnauthorized)
	}
	return raw, nil
}

type parsedAuthData struct {
	flags         byte
	signCount     uint32
	credentialID  []byte
	cosePublicKey []byte
}

func (v *WebAuthnVerifier) parseAuthenticatorData(raw []byte, requireAttested bool) (parsedAuthData, error) {
	const (
		minAuthDataLen = 37 // 32 rpIdHash + 1 flags + 4 signCount
		flagUP         = 0x01
		flagAT         = 0x40
	)
	if len(raw) < minAuthDataLen {
		return parsedAuthData{}, fmt.Errorf("%w: authenticatorData too short", ErrInvalidInput)
	}
	if subtle.ConstantTimeCompare(raw[:32], v.rpIDHash[:]) != 1 {
		return parsedAuthData{}, fmt.Errorf("%w: rpIdHash mismatch", ErrUnauthorized)
	}
	flags := raw[32]
	if flags&flagUP == 0 {
		return parsedAuthData{}, fmt.Errorf("%w: user presence flag not set", ErrUnauthorized)
	}
	signCount := binary.BigEndian.Uint32(raw[33:37])

	out := parsedAuthData{
		flags:     flags,
		signCount: signCount,
	}
	if !requireAttested {
		return out, nil
	}
	if flags&flagAT == 0 {
		return parsedAuthData{}, fmt.Errorf("%w: attested credential data flag not set", ErrInvalidInput)
	}
	// Attested credential data: 16-byte AAGUID + 2-byte credID length + credID + CBOR COSE key
	if len(raw) < minAuthDataLen+18 {
		return parsedAuthData{}, fmt.Errorf("%w: attested credential data truncated", ErrInvalidInput)
	}
	credIDLen := int(binary.BigEndian.Uint16(raw[minAuthDataLen+16 : minAuthDataLen+18]))
	credStart := minAuthDataLen + 18
	credEnd := credStart + credIDLen
	if credIDLen == 0 || credEnd >= len(raw) {
		return parsedAuthData{}, fmt.Errorf("%w: invalid attested credential id length", ErrInvalidInput)
	}
	out.credentialID = append([]byte(nil), raw[credStart:credEnd]...)
	_, nextIdx, err := decodeCBORValue(raw, credEnd, 0)
	if err != nil {
		return parsedAuthData{}, fmt.Errorf("%w: decode attested cose key: %w", ErrInvalidInput, err)
	}
	out.cosePublicKey = append([]byte(nil), raw[credEnd:nextIdx]...)
	return out, nil
}

// COSE algorithm identifiers per RFC 8152 / IANA COSE registry.
const (
	coseAlgES256 int64 = -7
	coseAlgEdDSA int64 = -8
	coseAlgRS256 int64 = -257
)

func parseCOSEPublicKey(coseBytes []byte) (crypto.PublicKey, int64, error) {
	val, _, err := decodeCBORValue(coseBytes, 0, 0)
	if err != nil {
		return nil, 0, err
	}
	m, ok := val.(map[any]any)
	if !ok {
		return nil, 0, fmt.Errorf("cose key is not a map")
	}
	kty, ok := cborInt64(m[int64(1)])
	if !ok {
		return nil, 0, fmt.Errorf("cose key missing kty")
	}
	alg, ok := cborInt64(m[int64(3)])
	if !ok {
		return nil, 0, fmt.Errorf("cose key missing alg")
	}

	switch kty {
	case 1: // OKP (Ed25519)
		crv, _ := cborInt64(m[int64(-1)])
		x, _ := m[int64(-2)].([]byte)
		if alg != coseAlgEdDSA || crv != 6 || len(x) != ed25519.PublicKeySize {
			return nil, 0, fmt.Errorf("invalid OKP Ed25519 COSE key")
		}
		return ed25519.PublicKey(append([]byte(nil), x...)), alg, nil

	case 2: // EC2 (P-256)
		crv, _ := cborInt64(m[int64(-1)])
		x, _ := m[int64(-2)].([]byte)
		y, _ := m[int64(-3)].([]byte)
		if alg != coseAlgES256 || crv != 1 || len(x) == 0 || len(x) > 32 || len(y) == 0 || len(y) > 32 {
			return nil, 0, fmt.Errorf("invalid EC2 P-256 COSE key")
		}
		var uncompressed [65]byte
		uncompressed[0] = 0x04
		copy(uncompressed[1+(32-len(x)):33], x)
		copy(uncompressed[33+(32-len(y)):65], y)
		pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), uncompressed[:])
		if err != nil {
			return nil, 0, fmt.Errorf("parse EC2 P-256 key: %w", err)
		}
		return pub, alg, nil

	case 3: // RSA
		nBytes, _ := m[int64(-1)].([]byte)
		eBytes, _ := m[int64(-2)].([]byte)
		if alg != coseAlgRS256 || len(nBytes) == 0 || len(eBytes) == 0 || len(eBytes) > 8 {
			return nil, 0, fmt.Errorf("invalid RSA COSE key")
		}
		n := new(big.Int).SetBytes(nBytes)
		if n.BitLen() < minSSHRSAKeyBits {
			return nil, 0, fmt.Errorf("RSA COSE key too small")
		}
		eBig := new(big.Int).SetBytes(eBytes)
		if !eBig.IsInt64() {
			return nil, 0, fmt.Errorf("RSA COSE exponent overflow")
		}
		return &rsa.PublicKey{N: n, E: int(eBig.Int64())}, alg, nil

	default:
		return nil, 0, fmt.Errorf("unsupported COSE kty %d", kty)
	}
}

func verifyWebAuthnSignature(pub crypto.PublicKey, alg int64, signedData, sig []byte) bool {
	switch alg {
	case coseAlgEdDSA:
		edPub, ok := pub.(ed25519.PublicKey)
		return ok && len(sig) == ed25519.SignatureSize && ed25519.Verify(edPub, signedData, sig)

	case coseAlgES256:
		ecPub, ok := pub.(*ecdsa.PublicKey)
		if !ok {
			return false
		}
		var ecSig struct {
			R, S *big.Int
		}
		if _, err := asn1.Unmarshal(sig, &ecSig); err != nil || ecSig.R == nil || ecSig.S == nil {
			return false
		}
		sum := sha256.Sum256(signedData)
		return ecdsa.Verify(ecPub, sum[:], ecSig.R, ecSig.S)

	case coseAlgRS256:
		rsaPub, ok := pub.(*rsa.PublicKey)
		if !ok {
			return false
		}
		sum := sha256.Sum256(signedData)
		return rsa.VerifyPKCS1v15(rsaPub, crypto.SHA256, sum[:], sig) == nil

	default:
		return false
	}
}

func cborInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case uint64:
		return int64(n), true
	default:
		return 0, false
	}
}

const maxCBORDepth = 16

func isComparableCBORKey(k any) bool {
	switch k.(type) {
	case int64, uint64, string, bool:
		return true
	default:
		return false
	}
}

// decodeCBORValue implements a minimal, strict RFC 8949 CBOR decoder covering
// the types used in WebAuthn attestationObject and COSE public keys.
func decodeCBORValue(data []byte, offset, depth int) (any, int, error) {
	if depth > maxCBORDepth {
		return nil, offset, fmt.Errorf("cbor nesting depth exceeds maximum %d", maxCBORDepth)
	}
	if offset >= len(data) {
		return nil, offset, fmt.Errorf("cbor unexpected EOF")
	}
	ib := data[offset]
	major := ib >> 5
	ai := ib & 0x1F
	offset++

	arg, next, err := decodeCBORArg(data, offset, ai)
	if err != nil {
		return nil, offset, err
	}
	offset = next

	switch major {
	case 0: // unsigned integer
		return int64(arg), offset, nil
	case 1: // negative integer (-1 - arg)
		return -1 - int64(arg), offset, nil
	case 2: // byte string
		n := int(arg)
		if n < 0 || offset+n > len(data) {
			return nil, offset, fmt.Errorf("cbor byte string out of bounds")
		}
		out := append([]byte(nil), data[offset:offset+n]...)
		return out, offset + n, nil
	case 3: // text string
		n := int(arg)
		if n < 0 || offset+n > len(data) {
			return nil, offset, fmt.Errorf("cbor text string out of bounds")
		}
		return string(data[offset : offset+n]), offset + n, nil
	case 4: // array
		n := int(arg)
		if n < 0 || n > 1024 {
			return nil, offset, fmt.Errorf("cbor array length %d invalid", n)
		}
		arr := make([]any, 0, n)
		for range n {
			elem, nx, err := decodeCBORValue(data, offset, depth+1)
			if err != nil {
				return nil, offset, err
			}
			arr = append(arr, elem)
			offset = nx
		}
		return arr, offset, nil
	case 5: // map
		n := int(arg)
		if n < 0 || n > 1024 {
			return nil, offset, fmt.Errorf("cbor map length %d invalid", n)
		}
		m := make(map[any]any, n)
		for range n {
			k, nx, err := decodeCBORValue(data, offset, depth+1)
			if err != nil {
				return nil, offset, err
			}
			if !isComparableCBORKey(k) {
				return nil, offset, fmt.Errorf("cbor map key type %T is not a comparable scalar", k)
			}
			v, nx, err := decodeCBORValue(data, nx, depth+1)
			if err != nil {
				return nil, offset, err
			}
			m[k] = v
			offset = nx
		}
		return m, offset, nil
	case 7: // simple values (false, true, null)
		switch ai {
		case 20:
			return false, offset, nil
		case 21:
			return true, offset, nil
		case 22, 23:
			return nil, offset, nil
		default:
			return nil, offset, fmt.Errorf("unsupported cbor simple value %d", ai)
		}
	default:
		return nil, offset, fmt.Errorf("unsupported cbor major type %d", major)
	}
}

func decodeCBORArg(data []byte, offset int, ai byte) (uint64, int, error) {
	switch {
	case ai < 24:
		return uint64(ai), offset, nil
	case ai == 24:
		if offset+1 > len(data) {
			return 0, offset, fmt.Errorf("cbor truncated 1-byte arg")
		}
		return uint64(data[offset]), offset + 1, nil
	case ai == 25:
		if offset+2 > len(data) {
			return 0, offset, fmt.Errorf("cbor truncated 2-byte arg")
		}
		return uint64(binary.BigEndian.Uint16(data[offset : offset+2])), offset + 2, nil
	case ai == 26:
		if offset+4 > len(data) {
			return 0, offset, fmt.Errorf("cbor truncated 4-byte arg")
		}
		return uint64(binary.BigEndian.Uint32(data[offset : offset+4])), offset + 4, nil
	case ai == 27:
		if offset+8 > len(data) {
			return 0, offset, fmt.Errorf("cbor truncated 8-byte arg")
		}
		return binary.BigEndian.Uint64(data[offset : offset+8]), offset + 8, nil
	default:
		return 0, offset, fmt.Errorf("unsupported cbor additional info %d", ai)
	}
}
