// Package fingerprint computes JA3 and JA4 TLS client fingerprints from raw
// TLS ClientHello bytes captured before the handshake is completed.
package fingerprint

import (
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
)

// ─── GREASE ───────────────────────────────────────────────────────────────────

// isGREASE returns true for GREASE values (RFC 8701).
// GREASE values have the form 0xXAXA where X is 0-F.
func isGREASE(v uint16) bool {
	return (v&0x0F) == 0x0A && (v>>8) == (v&0xFF)
}

// ─── ClientHello Parser ───────────────────────────────────────────────────────

type clientHelloInfo struct {
	Version            uint16
	CipherSuites       []uint16
	Extensions         []uint16 // type IDs in order of appearance
	SupportedGroups    []uint16 // extension 0x000a
	ECPointFormats     []uint8  // extension 0x000b
	SignatureAlgorithms []uint16 // extension 0x000d
	SupportedVersions  []uint16 // extension 0x002b
	SNI                string   // extension 0x0000
	ALPNProtocols      []string // extension 0x0010
}

// parseClientHello parses a raw TLS record containing a ClientHello message.
// It tolerates truncated data — fields are populated up to what's available.
func parseClientHello(data []byte) (*clientHelloInfo, error) {
	if len(data) < 9 {
		return nil, fmt.Errorf("data too short (%d bytes)", len(data))
	}

	// TLS Record Layer header (5 bytes)
	if data[0] != 0x16 {
		return nil, fmt.Errorf("not a TLS handshake record (type=0x%02x)", data[0])
	}
	recordLen := int(binary.BigEndian.Uint16(data[3:5]))
	end := 5 + recordLen
	if end > len(data) {
		end = len(data) // tolerate truncation
	}

	// Handshake message header (4 bytes)
	hs := data[5:end]
	if len(hs) < 4 {
		return nil, fmt.Errorf("handshake header too short")
	}
	if hs[0] != 0x01 {
		return nil, fmt.Errorf("not a ClientHello (type=0x%02x)", hs[0])
	}
	hsLen := int(uint32(hs[1])<<16 | uint32(hs[2])<<8 | uint32(hs[3]))
	bodyEnd := 4 + hsLen
	if bodyEnd > len(hs) {
		bodyEnd = len(hs)
	}
	body := hs[4:bodyEnd]

	info := &clientHelloInfo{}
	pos := 0

	// Client Version (2 bytes)
	if len(body) < pos+2 {
		return info, nil
	}
	info.Version = binary.BigEndian.Uint16(body[pos : pos+2])
	pos += 2

	// Random (32 bytes)
	if len(body) < pos+32 {
		return info, nil
	}
	pos += 32

	// Session ID
	if len(body) < pos+1 {
		return info, nil
	}
	sessionIDLen := int(body[pos])
	pos++
	if len(body) < pos+sessionIDLen {
		return info, nil
	}
	pos += sessionIDLen

	// Cipher Suites
	if len(body) < pos+2 {
		return info, nil
	}
	cipherLen := int(binary.BigEndian.Uint16(body[pos : pos+2]))
	pos += 2
	if len(body) < pos+cipherLen {
		return info, nil
	}
	for i := 0; i+1 < cipherLen; i += 2 {
		cs := binary.BigEndian.Uint16(body[pos+i : pos+i+2])
		if !isGREASE(cs) && cs != 0x00FF { // 0x00FF = TLS_EMPTY_RENEGOTIATION_INFO_SCSV
			info.CipherSuites = append(info.CipherSuites, cs)
		}
	}
	pos += cipherLen

	// Compression Methods
	if len(body) < pos+1 {
		return info, nil
	}
	comprLen := int(body[pos])
	pos++
	if len(body) < pos+comprLen {
		return info, nil
	}
	pos += comprLen

	// Extensions (optional)
	if len(body) < pos+2 {
		return info, nil
	}
	extsLen := int(binary.BigEndian.Uint16(body[pos : pos+2]))
	pos += 2
	extsEnd := pos + extsLen
	if extsEnd > len(body) {
		extsEnd = len(body)
	}

	for pos+4 <= extsEnd {
		extType := binary.BigEndian.Uint16(body[pos : pos+2])
		extLen := int(binary.BigEndian.Uint16(body[pos+2 : pos+4]))
		pos += 4
		if pos+extLen > extsEnd {
			break
		}
		extData := body[pos : pos+extLen]

		if !isGREASE(extType) {
			info.Extensions = append(info.Extensions, extType)
		}

		parseExtension(info, extType, extData)
		pos += extLen
	}

	return info, nil
}

func parseExtension(info *clientHelloInfo, extType uint16, data []byte) {
	switch extType {
	case 0x0000: // SNI
		// struct { ServerName list[<1..2^16-1>] }
		// each entry: uint8 name_type, uint16 name_len, bytes name
		if len(data) < 5 {
			return
		}
		// listLen := binary.BigEndian.Uint16(data[0:2])
		if data[2] != 0x00 { // name_type must be host_name
			return
		}
		nameLen := int(binary.BigEndian.Uint16(data[3:5]))
		if 5+nameLen > len(data) {
			return
		}
		info.SNI = string(data[5 : 5+nameLen])

	case 0x000a: // Supported Groups
		if len(data) < 2 {
			return
		}
		groupsLen := int(binary.BigEndian.Uint16(data[0:2]))
		for i := 2; i+1 < 2+groupsLen && i+1 < len(data); i += 2 {
			g := binary.BigEndian.Uint16(data[i : i+2])
			if !isGREASE(g) {
				info.SupportedGroups = append(info.SupportedGroups, g)
			}
		}

	case 0x000b: // EC Point Formats
		if len(data) < 1 {
			return
		}
		fmtLen := int(data[0])
		for i := 1; i <= fmtLen && i < len(data); i++ {
			info.ECPointFormats = append(info.ECPointFormats, data[i])
		}

	case 0x000d: // Signature Algorithms
		if len(data) < 2 {
			return
		}
		algLen := int(binary.BigEndian.Uint16(data[0:2]))
		for i := 2; i+1 < 2+algLen && i+1 < len(data); i += 2 {
			alg := binary.BigEndian.Uint16(data[i : i+2])
			info.SignatureAlgorithms = append(info.SignatureAlgorithms, alg)
		}

	case 0x0010: // ALPN
		if len(data) < 2 {
			return
		}
		alpnLen := int(binary.BigEndian.Uint16(data[0:2]))
		pos := 2
		for pos < 2+alpnLen && pos < len(data) {
			protoLen := int(data[pos])
			pos++
			if pos+protoLen > len(data) {
				break
			}
			info.ALPNProtocols = append(info.ALPNProtocols, string(data[pos:pos+protoLen]))
			pos += protoLen
		}

	case 0x002b: // Supported Versions
		if len(data) < 1 {
			return
		}
		verLen := int(data[0])
		for i := 1; i+1 < 1+verLen && i+1 < len(data); i += 2 {
			v := binary.BigEndian.Uint16(data[i : i+2])
			if !isGREASE(v) {
				info.SupportedVersions = append(info.SupportedVersions, v)
			}
		}
	}
}

// ─── JA3 ─────────────────────────────────────────────────────────────────────

// ComputeJA3 computes the JA3 fingerprint hash from raw TLS ClientHello bytes.
//
// Format: md5( SSLVersion,Ciphers,Extensions,EllipticCurves,EllipticCurvePointFormats )
func ComputeJA3(data []byte) (string, error) {
	info, err := parseClientHello(data)
	if err != nil {
		return "", err
	}

	var sb strings.Builder

	// SSLVersion
	sb.WriteString(fmt.Sprintf("%d", info.Version))
	sb.WriteByte(',')

	// Ciphers
	for i, c := range info.CipherSuites {
		if i > 0 {
			sb.WriteByte('-')
		}
		sb.WriteString(fmt.Sprintf("%d", c))
	}
	sb.WriteByte(',')

	// Extensions
	for i, e := range info.Extensions {
		if i > 0 {
			sb.WriteByte('-')
		}
		sb.WriteString(fmt.Sprintf("%d", e))
	}
	sb.WriteByte(',')

	// Elliptic Curves
	for i, g := range info.SupportedGroups {
		if i > 0 {
			sb.WriteByte('-')
		}
		sb.WriteString(fmt.Sprintf("%d", g))
	}
	sb.WriteByte(',')

	// EC Point Formats
	for i, f := range info.ECPointFormats {
		if i > 0 {
			sb.WriteByte('-')
		}
		sb.WriteString(fmt.Sprintf("%d", f))
	}

	hash := md5.Sum([]byte(sb.String()))
	return fmt.Sprintf("%x", hash), nil
}

// ─── JA4 ─────────────────────────────────────────────────────────────────────

// ComputeJA4 computes the JA4 fingerprint from raw TLS ClientHello bytes.
//
// Format: {proto}{version}{sni}{ciphers}{exts}{alpn}_{ciphers_hash}_{exts_sigalgos_hash}
func ComputeJA4(data []byte) (string, error) {
	info, err := parseClientHello(data)
	if err != nil {
		return "", err
	}

	// Protocol — always "t" (TLS) in this implementation
	proto := "t"

	// TLS version: prefer highest value from supported_versions extension
	tlsVer := info.Version
	for _, v := range info.SupportedVersions {
		if v > tlsVer {
			tlsVer = v
		}
	}
	verStr := tlsVersionString(tlsVer)

	// SNI flag
	sniFlag := "i"
	if info.SNI != "" {
		sniFlag = "d"
	}

	// Cipher and extension counts (capped at 99)
	cipherCount := fmt.Sprintf("%02d", min(len(info.CipherSuites), 99))
	extCount := fmt.Sprintf("%02d", min(len(info.Extensions), 99))

	// ALPN: first two characters of the first protocol value, or "00"
	alpnVal := "00"
	if len(info.ALPNProtocols) > 0 {
		p := info.ALPNProtocols[0]
		switch {
		case len(p) >= 2:
			alpnVal = p[:2]
		case len(p) == 1:
			alpnVal = p + "0"
		}
	}

	// JA4_a
	ja4a := proto + verStr + sniFlag + cipherCount + extCount + alpnVal

	// JA4_b — sorted cipher suites hash (first 12 hex chars of SHA-256)
	sortedCiphers := make([]string, len(info.CipherSuites))
	for i, c := range info.CipherSuites {
		sortedCiphers[i] = fmt.Sprintf("%04x", c)
	}
	sort.Strings(sortedCiphers)
	cb := sha256.Sum256([]byte(strings.Join(sortedCiphers, ",")))
	ja4b := fmt.Sprintf("%x", cb)[:12]

	// JA4_c — sorted extensions (excluding SNI=0x0000 and ALPN=0x0010), then
	//          signature algorithms appended after an underscore, hash truncated
	var filteredExts []string
	for _, e := range info.Extensions {
		if e != 0x0000 && e != 0x0010 {
			filteredExts = append(filteredExts, fmt.Sprintf("%04x", e))
		}
	}
	sort.Strings(filteredExts)

	sigAlgos := make([]string, len(info.SignatureAlgorithms))
	for i, a := range info.SignatureAlgorithms {
		sigAlgos[i] = fmt.Sprintf("%04x", a)
	}

	extSig := strings.Join(filteredExts, ",") + "_" + strings.Join(sigAlgos, ",")
	eb := sha256.Sum256([]byte(extSig))
	ja4c := fmt.Sprintf("%x", eb)[:12]

	return fmt.Sprintf("%s_%s_%s", ja4a, ja4b, ja4c), nil
}

func tlsVersionString(v uint16) string {
	switch v {
	case 0x0304:
		return "13"
	case 0x0303:
		return "12"
	case 0x0302:
		return "11"
	case 0x0301:
		return "10"
	default:
		return "00"
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
