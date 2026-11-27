package auth

import (
	"crypto/rsa"
	"crypto/sha1" //#nosec G505 -- RFC 4880 §12.2 mandates SHA-1 for OpenPGP v4 key fingerprints
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/mail"
	"strings"

	"golang.org/x/crypto/ssh"
)

const minSSHRSAKeyBits = 2048

// ParsedSSHKey holds validated OpenSSH public key metadata.
type ParsedSSHKey struct {
	Algorithm   string
	Fingerprint string
	Normalized  string
}

// ParseSSHPublicKey validates an OpenSSH public key line, enforces minimum key strength,
// and computes its SHA-256 fingerprint.
func ParseSSHPublicKey(raw string) (ParsedSSHKey, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ParsedSSHKey{}, fmt.Errorf("%w: ssh public key is required", ErrInvalidInput)
	}
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(trimmed))
	if err != nil {
		return ParsedSSHKey{}, fmt.Errorf("%w: parse ssh public key: %w", ErrInvalidInput, err)
	}

	alg := pub.Type()
	switch alg {
	case ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521:
		// Allowed modern algorithms.
	case ssh.KeyAlgoRSA:
		cpk, ok := pub.(ssh.CryptoPublicKey)
		if !ok {
			return ParsedSSHKey{}, fmt.Errorf("%w: unsupported rsa key encoding", ErrInvalidInput)
		}
		rsaPub, ok := cpk.CryptoPublicKey().(*rsa.PublicKey)
		if !ok || rsaPub.N.BitLen() < minSSHRSAKeyBits {
			return ParsedSSHKey{}, fmt.Errorf("%w: rsa ssh key must be at least %d bits", ErrInvalidInput, minSSHRSAKeyBits)
		}
	default:
		return ParsedSSHKey{}, fmt.Errorf("%w: unsupported ssh key algorithm %q", ErrInvalidInput, alg)
	}

	return ParsedSSHKey{
		Algorithm:   alg,
		Fingerprint: ssh.FingerprintSHA256(pub),
		Normalized:  strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))),
	}, nil
}

// ParsedGPGKey holds parsed OpenPGP public key metadata for commit signature verification.
type ParsedGPGKey struct {
	KeyID       string
	Fingerprint string
	Algorithm   string
	Emails      []string
	ArmoredKey  string
}

// ParseGPGPublicKey decodes an ASCII-armored OpenPGP public key block (RFC 4880 / 9580),
// extracting its fingerprint, long key ID, algorithm, and UID email addresses.
func ParseGPGPublicKey(armored string) (ParsedGPGKey, error) {
	trimmed := strings.TrimSpace(armored)
	raw, err := decodePGPArmor(trimmed)
	if err != nil {
		return ParsedGPGKey{}, fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}

	var (
		gotPrimary  bool
		fingerprint string
		keyID       string
		algorithm   string
		emails      []string
		seenEmail   = make(map[string]struct{})
	)

	offset := 0
	for offset < len(raw) {
		tag, body, next, err := readPGPPacket(raw, offset)
		if err != nil {
			return ParsedGPGKey{}, fmt.Errorf("%w: parse openpgp packet: %w", ErrInvalidInput, err)
		}
		offset = next

		switch tag {
		case 6: // Public-Key Packet (primary key)
			if gotPrimary {
				continue
			}
			fp, kid, alg, err := parsePGPPublicKeyPacket(body)
			if err != nil {
				return ParsedGPGKey{}, fmt.Errorf("%w: %w", ErrInvalidInput, err)
			}
			fingerprint = fp
			keyID = kid
			algorithm = alg
			gotPrimary = true

		case 13: // User ID Packet
			if email := extractEmailFromUID(string(body)); email != "" {
				if _, exists := seenEmail[email]; !exists {
					seenEmail[email] = struct{}{}
					emails = append(emails, email)
				}
			}
		}
	}

	if !gotPrimary {
		return ParsedGPGKey{}, fmt.Errorf("%w: openpgp block contains no primary public key packet", ErrInvalidInput)
	}

	return ParsedGPGKey{
		KeyID:       keyID,
		Fingerprint: fingerprint,
		Algorithm:   algorithm,
		Emails:      emails,
		ArmoredKey:  trimmed,
	}, nil
}

func decodePGPArmor(armored string) ([]byte, error) {
	const (
		beginMarker = "-----BEGIN PGP PUBLIC KEY BLOCK-----"
		endMarker   = "-----END PGP PUBLIC KEY BLOCK-----"
	)
	lines := strings.Split(strings.ReplaceAll(armored, "\r\n", "\n"), "\n")
	startIdx := -1
	endIdx := -1
	for i, line := range lines {
		l := strings.TrimSpace(line)
		if l == beginMarker && startIdx == -1 {
			startIdx = i
		} else if l == endMarker && startIdx != -1 {
			endIdx = i
			break
		}
	}
	if startIdx == -1 || endIdx == -1 || endIdx <= startIdx+1 {
		return nil, fmt.Errorf("missing PGP PUBLIC KEY BLOCK armor markers")
	}

	bodyStart := startIdx + 1
	hasHeader := false
	for i := bodyStart; i < endIdx; i++ {
		l := strings.TrimSpace(lines[i])
		if l == "" {
			bodyStart = i + 1
			break
		}
		if strings.Contains(l, ":") {
			hasHeader = true
		} else if !hasHeader {
			break
		}
	}

	var b64Builder strings.Builder
	var crcEncoded string
	for i := bodyStart; i < endIdx; i++ {
		l := strings.TrimSpace(lines[i])
		if l == "" {
			continue
		}
		if strings.HasPrefix(l, "=") && len(l) == 5 {
			crcEncoded = l[1:]
			continue
		}
		b64Builder.WriteString(l)
	}

	decoded, err := base64.StdEncoding.DecodeString(b64Builder.String())
	if err != nil || len(decoded) == 0 {
		return nil, fmt.Errorf("invalid base64 in openpgp armor")
	}
	if crcEncoded != "" {
		wantCRC, err := base64.StdEncoding.DecodeString(crcEncoded)
		if err != nil || len(wantCRC) != 3 {
			return nil, fmt.Errorf("invalid openpgp armor crc24 encoding")
		}
		got := crc24OpenPGP(decoded)
		want := uint32(wantCRC[0])<<16 | uint32(wantCRC[1])<<8 | uint32(wantCRC[2])
		if got != want {
			return nil, fmt.Errorf("openpgp armor crc24 checksum mismatch")
		}
	}
	return decoded, nil
}

func crc24OpenPGP(data []byte) uint32 {
	const (
		crcInit = 0xB704CE
		crcPoly = 0x1864CFB
	)
	crc := uint32(crcInit)
	for _, b := range data {
		crc ^= uint32(b) << 16
		for range 8 {
			crc <<= 1
			if crc&0x1000000 != 0 {
				crc ^= crcPoly
			}
		}
	}
	return crc & 0xFFFFFF
}

func readPGPPacket(buf []byte, offset int) (tag byte, body []byte, next int, err error) {
	if offset >= len(buf) {
		return 0, nil, offset, fmt.Errorf("unexpected EOF")
	}
	hdr := buf[offset]
	if hdr&0x80 == 0 {
		return 0, nil, offset, fmt.Errorf("invalid openpgp packet header byte 0x%02x", hdr)
	}
	offset++

	var bodyLen int
	if hdr&0x40 != 0 {
		tag = hdr & 0x3F
		if offset >= len(buf) {
			return 0, nil, offset, fmt.Errorf("truncated new-format packet length")
		}
		first := buf[offset]
		offset++
		switch {
		case first < 192:
			bodyLen = int(first)
		case first < 224:
			if offset >= len(buf) {
				return 0, nil, offset, fmt.Errorf("truncated 2-octet packet length")
			}
			bodyLen = ((int(first) - 192) << 8) + int(buf[offset]) + 192
			offset++
		case first == 255:
			if offset+4 > len(buf) {
				return 0, nil, offset, fmt.Errorf("truncated 5-octet packet length")
			}
			bodyLen = int(binary.BigEndian.Uint32(buf[offset : offset+4]))
			offset += 4
		default:
			return 0, nil, offset, fmt.Errorf("partial-body length packets are unsupported")
		}
	} else {
		tag = (hdr >> 2) & 0x0F
		lenType := hdr & 0x03
		switch lenType {
		case 0:
			if offset >= len(buf) {
				return 0, nil, offset, fmt.Errorf("truncated 1-octet old packet length")
			}
			bodyLen = int(buf[offset])
			offset++
		case 1:
			if offset+2 > len(buf) {
				return 0, nil, offset, fmt.Errorf("truncated 2-octet old packet length")
			}
			bodyLen = int(binary.BigEndian.Uint16(buf[offset : offset+2]))
			offset += 2
		case 2:
			if offset+4 > len(buf) {
				return 0, nil, offset, fmt.Errorf("truncated 4-octet old packet length")
			}
			bodyLen = int(binary.BigEndian.Uint32(buf[offset : offset+4]))
			offset += 4
		case 3:
			bodyLen = len(buf) - offset
		}
	}

	if bodyLen < 0 || offset+bodyLen > len(buf) {
		return 0, nil, offset, fmt.Errorf("packet body exceeds buffer")
	}
	return tag, buf[offset : offset+bodyLen], offset + bodyLen, nil
}

func parsePGPPublicKeyPacket(body []byte) (fingerprint, keyID, alg string, err error) {
	if len(body) < 6 {
		return "", "", "", fmt.Errorf("openpgp public key packet too short")
	}
	version := body[0]
	algByte := body[5]
	switch version {
	case 4:
		h := sha1.New() //#nosec G401 -- RFC 4880 §12.2 mandates SHA-1 for OpenPGP v4 key fingerprints
		var prefix [3]byte
		prefix[0] = 0x99
		binary.BigEndian.PutUint16(prefix[1:], uint16(len(body)))
		_, _ = h.Write(prefix[:])
		_, _ = h.Write(body)
		fp := strings.ToUpper(hex.EncodeToString(h.Sum(nil)))
		return fp, fp[len(fp)-16:], pgpAlgorithmName(algByte), nil

	case 6:
		if len(body) < 10 {
			return "", "", "", fmt.Errorf("openpgp v6 public key packet too short")
		}
		h := sha256.New()
		var prefix [5]byte
		prefix[0] = 0x9B
		binary.BigEndian.PutUint32(prefix[1:], uint32(len(body)))
		_, _ = h.Write(prefix[:])
		_, _ = h.Write(body)
		fp := strings.ToUpper(hex.EncodeToString(h.Sum(nil)))
		return fp, fp[:16], pgpAlgorithmName(algByte), nil

	default:
		return "", "", "", fmt.Errorf("unsupported openpgp key version %d", version)
	}
}

func pgpAlgorithmName(alg byte) string {
	switch alg {
	case 1, 2, 3:
		return "gpg-rsa"
	case 17:
		return "gpg-dsa"
	case 19:
		return "gpg-ecdsa"
	case 22, 27:
		return "gpg-ed25519"
	default:
		return fmt.Sprintf("gpg-alg-%d", alg)
	}
}

func extractEmailFromUID(uid string) string {
	uid = strings.TrimSpace(uid)
	if uid == "" {
		return ""
	}
	if addr, err := mail.ParseAddress(uid); err == nil && addr.Address != "" {
		return strings.ToLower(strings.TrimSpace(addr.Address))
	}
	if start := strings.LastIndexByte(uid, '<'); start >= 0 {
		if end := strings.IndexByte(uid[start+1:], '>'); end > 0 {
			candidate := strings.TrimSpace(uid[start+1 : start+1+end])
			if strings.Contains(candidate, "@") {
				return strings.ToLower(candidate)
			}
		}
	}
	return ""
}
