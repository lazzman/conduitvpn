// Package inbound manages dynamically configurable multi-protocol proxy
// listeners (HTTP+SOCKS5 mixed, VLESS TLS/WS, VMess TCP/WS, Hysteria2) bound
// to reusable RouteGroups.
package inbound

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strings"
	"unicode/utf8"

	"conduitvpn/internal/state"
)

const (
	ProtoMixed     = "mixed"
	ProtoVLESS     = "vless"
	ProtoVMess     = "vmess"
	ProtoHysteria2 = "hysteria2"

	TransportTCP = "tcp"
	TransportWS  = "ws"

	DefaultServerName = "conduitvpn.local"
	MaxInbounds       = 32
)

var (
	ErrInboundNotFound   = errors.New("inbound not found")
	ErrInboundExists     = errors.New("inbound id already exists")
	ErrInboundInvalid    = errors.New("invalid inbound configuration")
	ErrInboundLimit      = errors.New("inbound limit reached")
	ErrPortConflict      = errors.New("inbound port conflicts with another listener")
	ErrRouteGroupMissing = errors.New("target route group does not exist")
)

// networkProto returns the underlying transport layer ("tcp" or "udp") used
// for port conflict detection. TCP and UDP may share the same port number.
func networkProto(protocol string) string {
	if protocol == ProtoHysteria2 {
		return "udp"
	}
	return "tcp"
}

func isSingboxProtocol(protocol string) bool {
	switch protocol {
	case ProtoVLESS, ProtoVMess, ProtoHysteria2:
		return true
	default:
		return false
	}
}

func normalizeAndValidate(in state.Inbound, uiPort int, allowEmptyID bool) (state.Inbound, error) {
	in.ID = strings.ToLower(strings.TrimSpace(in.ID))
	in.Name = strings.TrimSpace(in.Name)
	in.Protocol = strings.ToLower(strings.TrimSpace(in.Protocol))
	in.Listen = strings.TrimSpace(in.Listen)
	in.RouteGroupID = strings.ToLower(strings.TrimSpace(in.RouteGroupID))
	in.Username = strings.TrimSpace(in.Username)
	in.UUID = strings.TrimSpace(in.UUID)
	in.Transport = strings.ToLower(strings.TrimSpace(in.Transport))
	in.WSPath = strings.TrimSpace(in.WSPath)
	in.WSHost = strings.TrimSpace(in.WSHost)
	in.ServerName = strings.TrimSpace(in.ServerName)
	in.TLSCertPath = strings.TrimSpace(in.TLSCertPath)
	in.TLSKeyPath = strings.TrimSpace(in.TLSKeyPath)

	switch in.Protocol {
	case ProtoMixed, ProtoVLESS, ProtoVMess, ProtoHysteria2:
	default:
		return state.Inbound{}, fmt.Errorf("%w: unsupported protocol %q (want mixed|vless|vmess|hysteria2)", ErrInboundInvalid, in.Protocol)
	}

	in.Listen = normalizeListenHost(in.Listen)
	if in.Listen == "" {
		return state.Inbound{}, fmt.Errorf("%w: invalid listen address", ErrInboundInvalid)
	}

	if in.Port < 1 || in.Port > 65535 {
		return state.Inbound{}, fmt.Errorf("%w: port must be between 1 and 65535", ErrInboundInvalid)
	}
	if uiPort > 0 && networkProto(in.Protocol) == "tcp" && in.Port == uiPort {
		return state.Inbound{}, fmt.Errorf("%w: port %d is reserved by the Web UI", ErrPortConflict, in.Port)
	}

	if in.RouteGroupID == "" {
		in.RouteGroupID = state.DefaultRouteGroupID
	}

	if (in.TLSCertPath == "") != (in.TLSKeyPath == "") {
		return state.Inbound{}, fmt.Errorf("%w: tls_cert_path and tls_key_path must be set together", ErrInboundInvalid)
	}

	switch in.Protocol {
	case ProtoMixed:
		in.UUID = ""
		in.Transport = ""
		in.WSPath = ""
		in.WSHost = ""
		in.TLS = false
		in.ServerName = ""
		in.TLSCertPath = ""
		in.TLSKeyPath = ""
		in.ObfsPassword = ""
		if strings.Contains(in.Username, ":") {
			return state.Inbound{}, fmt.Errorf("%w: mixed username must not contain ':'", ErrInboundInvalid)
		}
		if len(in.Username) > 255 {
			return state.Inbound{}, fmt.Errorf("%w: mixed username must be at most 255 bytes", ErrInboundInvalid)
		}
		if len(in.Password) > 255 {
			return state.Inbound{}, fmt.Errorf("%w: mixed password must be at most 255 bytes", ErrInboundInvalid)
		}
		if !isLoopbackHost(in.Listen) {
			if in.Username == "" || in.Password == "" {
				return state.Inbound{}, fmt.Errorf("%w: non-loopback mixed inbound requires username and password", ErrInboundInvalid)
			}
			if utf8.RuneCountInString(in.Password) < 16 {
				return state.Inbound{}, fmt.Errorf("%w: non-loopback mixed password must be at least 16 characters", ErrInboundInvalid)
			}
		}

	case ProtoVLESS:
		in.Username = ""
		in.Password = ""
		in.ObfsPassword = ""
		if in.Transport == "" {
			in.Transport = TransportTCP
		}
		if in.Transport != TransportTCP && in.Transport != TransportWS {
			return state.Inbound{}, fmt.Errorf("%w: vless transport must be tcp or ws", ErrInboundInvalid)
		}
		// Phase 2 supports VLESS over TLS (TCP+TLS or WS+TLS).
		in.TLS = true
		if in.UUID == "" {
			u, err := generateUUIDv4()
			if err != nil {
				return state.Inbound{}, err
			}
			in.UUID = u
		} else if !validUUID(in.UUID) {
			return state.Inbound{}, fmt.Errorf("%w: invalid vless uuid %q", ErrInboundInvalid, in.UUID)
		}
		if in.Transport == TransportWS {
			in.WSPath = normalizeWSPath(in.WSPath)
		} else {
			in.WSPath = ""
			in.WSHost = ""
		}
		if in.ServerName == "" && in.TLSCertPath == "" && in.TLSKeyPath == "" {
			in.ServerName = DefaultServerName
		}

	case ProtoVMess:
		in.Username = ""
		in.Password = ""
		in.ObfsPassword = ""
		if in.Transport == "" {
			in.Transport = TransportTCP
		}
		if in.Transport != TransportTCP && in.Transport != TransportWS {
			return state.Inbound{}, fmt.Errorf("%w: vmess transport must be tcp or ws", ErrInboundInvalid)
		}
		if in.UUID == "" {
			u, err := generateUUIDv4()
			if err != nil {
				return state.Inbound{}, err
			}
			in.UUID = u
		} else if !validUUID(in.UUID) {
			return state.Inbound{}, fmt.Errorf("%w: invalid vmess uuid %q", ErrInboundInvalid, in.UUID)
		}
		if in.Transport == TransportWS {
			in.WSPath = normalizeWSPath(in.WSPath)
		} else {
			in.WSPath = ""
			in.WSHost = ""
		}
		if in.TLS {
			if in.ServerName == "" && in.TLSCertPath == "" && in.TLSKeyPath == "" {
				in.ServerName = DefaultServerName
			}
		} else {
			in.ServerName = ""
			in.TLSCertPath = ""
			in.TLSKeyPath = ""
		}

	case ProtoHysteria2:
		in.Username = ""
		in.UUID = ""
		in.Transport = ""
		in.WSPath = ""
		in.WSHost = ""
		in.TLS = true
		if in.Password == "" {
			p, err := generateStrongPassword(24)
			if err != nil {
				return state.Inbound{}, err
			}
			in.Password = p
		} else if utf8.RuneCountInString(in.Password) < 16 {
			return state.Inbound{}, fmt.Errorf("%w: hysteria2 password must be at least 16 characters", ErrInboundInvalid)
		}
		if in.ServerName == "" && in.TLSCertPath == "" && in.TLSKeyPath == "" {
			in.ServerName = DefaultServerName
		}
	}

	if in.ID == "" {
		if !allowEmptyID {
			return state.Inbound{}, fmt.Errorf("%w: inbound id is required", ErrInboundInvalid)
		}
	} else if !validInboundID(in.ID) {
		return state.Inbound{}, fmt.Errorf("%w: invalid id %q (use 1-32 lowercase letters, digits, or hyphens)", ErrInboundInvalid, in.ID)
	}
	if in.Name == "" {
		in.Name = fmt.Sprintf("%s-%d", strings.ToUpper(in.Protocol), in.Port)
	}
	return in, nil
}

func normalizeWSPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return "/ws"
	}
	if !strings.HasPrefix(path, "/") {
		return "/" + path
	}
	return path
}

func normalizeListenHost(host string) string {
	h := strings.Trim(strings.TrimSpace(host), "[]")
	if h == "" || strings.EqualFold(h, "localhost") {
		return "127.0.0.1"
	}
	ip := net.ParseIP(h)
	if ip == nil {
		return ""
	}
	return ip.String()
}

// ValidateShareHost strips an optional :port and validates that host is either
// a valid IP literal or an RFC 1123 hostname safe to embed in URI authority
// sections (preventing query/fragment/userinfo injection). Empty input returns
// ("", true).
func ValidateShareHost(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", true
	}
	if strings.ContainsAny(s, " \t\r\n/?#@\\") {
		return "", false
	}
	if h, _, err := net.SplitHostPort(s); err == nil {
		s = h
	}
	s = strings.Trim(s, "[]")
	if s == "" {
		return "", false
	}
	if ip := net.ParseIP(s); ip != nil {
		return ip.String(), true
	}
	if strings.Contains(s, ":") || len(s) > 253 {
		return "", false
	}
	clean := strings.TrimSuffix(s, ".")
	if clean == "" {
		return "", false
	}
	labels := strings.Split(clean, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return "", false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return "", false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-'
			if !ok {
				return "", false
			}
		}
	}
	return clean, true
}

func isLoopbackHost(host string) bool {
	h := strings.Trim(strings.TrimSpace(host), "[]")
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func validInboundID(id string) bool {
	if len(id) == 0 || len(id) > 32 {
		return false
	}
	for i, r := range id {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if i == 0 && !isAlphaNum {
			return false
		}
		if !isAlphaNum && r != '-' {
			return false
		}
	}
	return true
}

func isAllDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, ch := range value {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

func slugifyInboundBase(name string, maxLen int) string {
	var builder strings.Builder
	prevDash := false
	for _, ch := range strings.ToLower(strings.TrimSpace(name)) {
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') {
			builder.WriteRune(ch)
			prevDash = false
		} else if !prevDash && builder.Len() > 0 {
			builder.WriteByte('-')
			prevDash = true
		}
		if builder.Len() >= maxLen {
			break
		}
	}
	return strings.Trim(builder.String(), "-")
}

func generateUniqueInboundID(rawName, protocol string, exists func(string) bool) string {
	isTaken := func(id string) bool {
		return exists != nil && exists(id)
	}
	slug := slugifyInboundBase(rawName, 24)
	if slug != "" {
		base := slug
		if isAllDigits(slug) {
			base = protocol + "-" + slug
			if len(base) > 24 {
				base = strings.TrimRight(base[:24], "-")
			}
		}
		if validInboundID(base) && !isTaken(base) {
			return base
		}
		for num := 2; num <= 9999; num++ {
			suffix := fmt.Sprintf("-%d", num)
			prefix := base
			if maxPrefix := 32 - len(suffix); len(prefix) > maxPrefix {
				prefix = strings.TrimRight(prefix[:maxPrefix], "-")
			}
			if prefix == "" {
				prefix = protocol
			}
			cand := prefix + suffix
			if validInboundID(cand) && !isTaken(cand) {
				return cand
			}
		}
	}

	prefix := protocol
	if !validInboundID(prefix) || len(prefix) > 20 {
		prefix = "in"
	}
	for attempt := 0; attempt < 64; attempt++ {
		var buf [3]byte
		if _, err := rand.Read(buf[:]); err == nil {
			cand := prefix + "-" + hex.EncodeToString(buf[:])
			if validInboundID(cand) && !isTaken(cand) {
				return cand
			}
		}
	}
	for num := 1; ; num++ {
		cand := fmt.Sprintf("%s-%d", prefix, num)
		if validInboundID(cand) && !isTaken(cand) {
			return cand
		}
	}
}

func generateUUIDv4() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant RFC 4122
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

func validUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			isHex := (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
			if !isHex {
				return false
			}
		}
	}
	return true
}

func generateStrongPassword(length int) (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	max := big.NewInt(int64(len(alphabet)))
	out := make([]byte, length)
	for i := range out {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		out[i] = alphabet[n.Int64()]
	}
	return string(out), nil
}
