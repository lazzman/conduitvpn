package inbound

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"conduitvpn/internal/state"
)

// BuildShareURIs returns standard client import URIs for an inbound.
// publicHost overrides the listen address when the listener binds to a
// wildcard address (0.0.0.0 / ::) or when accessed via a public domain/IP.
func BuildShareURIs(in state.Inbound, publicHost string) map[string]string {
	host := resolveShareHost(in.Listen, publicHost)
	hostPort := net.JoinHostPort(host, strconv.Itoa(in.Port))
	remark := url.PathEscape(in.Name)
	selfSigned := in.TLSCertPath == "" && in.TLSKeyPath == ""

	switch in.Protocol {
	case ProtoMixed:
		auth := ""
		if in.Username != "" || in.Password != "" {
			auth = url.UserPassword(in.Username, in.Password).String() + "@"
		}
		return map[string]string{
			"http":   fmt.Sprintf("http://%s%s", auth, hostPort),
			"socks5": fmt.Sprintf("socks5://%s%s", auth, hostPort),
		}

	case ProtoVLESS:
		q := url.Values{}
		q.Set("encryption", "none")
		q.Set("security", "tls")
		transport := in.Transport
		if transport == "" {
			transport = TransportTCP
		}
		q.Set("type", transport)
		if in.ServerName != "" {
			q.Set("sni", in.ServerName)
		}
		if selfSigned {
			q.Set("allowInsecure", "1")
		}
		if transport == TransportWS {
			q.Set("path", normalizeWSPath(in.WSPath))
			if in.WSHost != "" {
				q.Set("host", in.WSHost)
			}
		}
		uri := fmt.Sprintf("vless://%s@%s?%s#%s", url.PathEscape(in.UUID), hostPort, q.Encode(), remark)
		return map[string]string{"vless": uri}

	case ProtoVMess:
		transport := in.Transport
		if transport == "" {
			transport = TransportTCP
		}
		payload := map[string]string{
			"v":    "2",
			"ps":   in.Name,
			"add":  host,
			"port": strconv.Itoa(in.Port),
			"id":   in.UUID,
			"aid":  "0",
			"scy":  "auto",
			"net":  transport,
			"type": "none",
			"host": "",
			"path": "",
			"tls":  "",
			"sni":  "",
		}
		if transport == TransportWS {
			payload["path"] = normalizeWSPath(in.WSPath)
			payload["host"] = in.WSHost
		}
		if in.TLS {
			payload["tls"] = "tls"
			payload["sni"] = in.ServerName
			if selfSigned {
				payload["allowInsecure"] = "1"
			}
		}
		raw, _ := json.Marshal(payload)
		return map[string]string{
			"vmess": "vmess://" + base64.StdEncoding.EncodeToString(raw),
		}

	case ProtoHysteria2:
		q := url.Values{}
		if in.ServerName != "" {
			q.Set("sni", in.ServerName)
		}
		if selfSigned {
			q.Set("insecure", "1")
		}
		if in.ObfsPassword != "" {
			q.Set("obfs", "salamander")
			q.Set("obfs-password", in.ObfsPassword)
		}
		uri := fmt.Sprintf("hysteria2://%s@%s?%s#%s", url.User(in.Password).String(), hostPort, q.Encode(), remark)
		return map[string]string{"hysteria2": uri}
	}
	return nil
}

func resolveShareHost(listen, publicHost string) string {
	cleanPublic, ok := ValidateShareHost(publicHost)
	if !ok {
		cleanPublic = ""
	}
	listenClean := strings.Trim(strings.TrimSpace(listen), "[]")
	if isWildcardHost(listenClean) {
		if cleanPublic != "" && !isWildcardHost(cleanPublic) {
			return cleanPublic
		}
		if listenClean == "::" {
			return "::1"
		}
		return "127.0.0.1"
	}
	if cleanPublic != "" && !isLoopbackHost(listenClean) && !isLoopbackHost(cleanPublic) && !isWildcardHost(cleanPublic) {
		return cleanPublic
	}
	return listenClean
}

func isWildcardHost(host string) bool {
	return host == "" || host == "0.0.0.0" || host == "::"
}
