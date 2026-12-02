package proxyuri

import (
	"encoding/base64"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

type ParseOptions struct{}

type PoolMember struct {
	RawURL        string
	NormalizedURL string
	Scheme        string
	Name          string
	SortOrder     int
	Weight        int
	Priority      int
}

type LineError struct {
	Line    int
	Raw     string
	Message string
}

type ParseResult struct {
	Errors         []LineError
	DuplicateCount int
}

func ParsePoolLinks(input string, opts ParseOptions) ([]PoolMember, ParseResult) {
	var result ParseResult
	members := make([]PoolMember, 0)
	seen := make(map[string]struct{})
	lines := strings.Split(input, "\n")
	for i, rawLine := range lines {
		lineNo := i + 1
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		member, err := parseLine(line, opts)
		if err != nil {
			result.Errors = append(result.Errors, LineError{Line: lineNo, Raw: line, Message: err.Error()})
			continue
		}
		if _, ok := seen[member.NormalizedURL]; ok {
			result.DuplicateCount++
			continue
		}
		seen[member.NormalizedURL] = struct{}{}
		member.RawURL = line
		member.SortOrder = len(members)
		if member.Weight <= 0 {
			member.Weight = 1
		}
		members = append(members, member)
	}
	return members, result
}

func parseLine(raw string, opts ParseOptions) (PoolMember, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return PoolMember{}, fmt.Errorf("invalid proxy URL")
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	switch scheme {
	case "http", "https", "socks5", "socks5h":
		return parseStandardURL(raw, u, scheme)
	case "ss":
		return parseSSURL(raw, u)
	case "direct":
		return PoolMember{}, fmt.Errorf("direct proxy is not allowed in proxy pool")
	default:
		return PoolMember{}, fmt.Errorf("unsupported proxy scheme %q", scheme)
	}
}

func parseStandardURL(raw string, u *url.URL, scheme string) (PoolMember, error) {
	if u.Hostname() == "" {
		return PoolMember{}, fmt.Errorf("proxy host is required")
	}
	port, err := parsePort(u)
	if err != nil {
		return PoolMember{}, err
	}
	normalized := &url.URL{
		Scheme: scheme,
		Host:   net.JoinHostPort(strings.ToLower(u.Hostname()), strconv.Itoa(port)),
	}
	if u.User != nil {
		username := u.User.Username()
		password, hasPassword := u.User.Password()
		if hasPassword {
			normalized.User = url.UserPassword(username, password)
		} else if username != "" {
			normalized.User = url.User(username)
		}
	}
	return PoolMember{Scheme: scheme, NormalizedURL: normalized.String(), Name: fragmentName(u)}, nil
}

func parseSSURL(raw string, u *url.URL) (PoolMember, error) {
	if u.Query().Get("plugin") != "" {
		return PoolMember{}, fmt.Errorf("ss plugin is not supported")
	}
	name := fragmentName(u)
	withoutFragment := raw
	if idx := strings.IndexByte(withoutFragment, '#'); idx >= 0 {
		withoutFragment = withoutFragment[:idx]
	}
	if idx := strings.IndexByte(withoutFragment, '?'); idx >= 0 {
		query, _ := url.ParseQuery(withoutFragment[idx+1:])
		if query.Get("plugin") != "" {
			return PoolMember{}, fmt.Errorf("ss plugin is not supported")
		}
		withoutFragment = withoutFragment[:idx]
	}
	payload := strings.TrimPrefix(withoutFragment, "ss://")
	if strings.Contains(payload, "@") {
		parsed, err := url.Parse(withoutFragment)
		if err != nil {
			return PoolMember{}, fmt.Errorf("invalid ss URL")
		}
		method := parsed.User.Username()
		password, ok := parsed.User.Password()
		if method == "" || !ok || password == "" {
			return PoolMember{}, fmt.Errorf("ss method and password are required")
		}
		if strings.HasPrefix(strings.ToLower(method), "2022-blake3-") {
			return PoolMember{}, fmt.Errorf("ss2022 method is not supported")
		}
		port, err := parsePort(parsed)
		if err != nil {
			return PoolMember{}, err
		}
		normalized := &url.URL{Scheme: "ss", Host: net.JoinHostPort(strings.ToLower(parsed.Hostname()), strconv.Itoa(port)), User: url.UserPassword(method, password)}
		return PoolMember{Scheme: "ss", NormalizedURL: normalized.String(), Name: name}, nil
	}
	decoded, err := decodeBase64URLString(payload)
	if err != nil {
		return PoolMember{}, fmt.Errorf("invalid ss base64 payload")
	}
	parsed, err := url.Parse("ss://" + decoded)
	if err != nil || parsed.User == nil || parsed.Hostname() == "" {
		return PoolMember{}, fmt.Errorf("invalid ss decoded payload")
	}
	method := parsed.User.Username()
	password, ok := parsed.User.Password()
	if method == "" || !ok || password == "" {
		return PoolMember{}, fmt.Errorf("ss method and password are required")
	}
	if strings.HasPrefix(strings.ToLower(method), "2022-blake3-") {
		return PoolMember{}, fmt.Errorf("ss2022 method is not supported")
	}
	port, err := parsePort(parsed)
	if err != nil {
		return PoolMember{}, err
	}
	normalized := &url.URL{Scheme: "ss", Host: net.JoinHostPort(strings.ToLower(parsed.Hostname()), strconv.Itoa(port)), User: url.UserPassword(method, password)}
	return PoolMember{Scheme: "ss", NormalizedURL: normalized.String(), Name: name}, nil
}

func decodeBase64URLString(s string) (string, error) {
	candidates := []string{s}
	if m := len(s) % 4; m != 0 {
		candidates = append(candidates, s+strings.Repeat("=", 4-m))
	}
	encodings := []*base64.Encoding{base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.RawURLEncoding}
	var lastErr error
	for _, candidate := range candidates {
		for _, enc := range encodings {
			b, err := enc.DecodeString(candidate)
			if err == nil {
				return string(b), nil
			}
			lastErr = err
		}
	}
	return "", lastErr
}

func parsePort(u *url.URL) (int, error) {
	if u.Hostname() == "" {
		return 0, fmt.Errorf("proxy host is required")
	}
	portText := u.Port()
	if portText == "" {
		return 0, fmt.Errorf("proxy port is required")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("proxy port is invalid")
	}
	return port, nil
}

func fragmentName(u *url.URL) string {
	name, err := url.QueryUnescape(u.Fragment)
	if err != nil {
		return strings.TrimSpace(u.Fragment)
	}
	return strings.TrimSpace(name)
}

func SortedNormalizedURLs(members []PoolMember) []string {
	out := make([]string, 0, len(members))
	for _, m := range members {
		out = append(out, m.NormalizedURL)
	}
	sort.Strings(out)
	return out
}
