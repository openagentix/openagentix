package registry

import (
	"net/netip"
	"strconv"
	"strings"
)

// normalOrigin puts the origin of a URL (or an origin) in normal form: scheme://host[:port], with
//   - the scheme and the host in lower case, no user information, no path, query or fragment;
//   - no trailing dot on the host, and no percent escape in it (a host with % is not normal);
//   - a name in ASCII only (an international name is written as punycode: no IDNA library is in go.mod, so a non-ASCII name has no normal form);
//   - an IPv4 address as four decimal parts without leading zeros (any other IPv4 form, such as 10.1 or 2130706433 or 0x7f.1, has no normal form),
//     an IPv6 address in canonical form in brackets, and an IPv4-mapped IPv6 address as the IPv4 address;
//   - the port as a number between 1 and 65535, dropped when it is the default of http (80) or https (443).
//
// ok is false when the input cannot be put in normal form. A source whose origin has no normal form is blocked (fail closed).
// The catalog's egress code answers another question (is a name inside a platform namespace), so this is not shared with it.
func normalOrigin(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	scheme, rest, found := strings.Cut(raw, "://")
	if !found || scheme == "" || !validScheme(scheme) {
		return "", false
	}
	scheme = strings.ToLower(scheme)
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	if strings.ContainsAny(rest, "\\ \t\r\n") {
		return "", false
	}
	if i := strings.LastIndexByte(rest, '@'); i >= 0 {
		rest = rest[i+1:]
	}
	if rest == "" || strings.Contains(rest, "%") {
		return "", false
	}
	host, port := rest, ""
	bracket := strings.HasPrefix(rest, "[")
	if bracket {
		end := strings.IndexByte(rest, ']')
		if end < 0 {
			return "", false
		}
		host = rest[1:end]
		after := rest[end+1:]
		if after != "" {
			if after[0] != ':' {
				return "", false
			}
			port = after[1:]
		}
	} else if i := strings.LastIndexByte(rest, ':'); i >= 0 {
		host, port = rest[:i], rest[i+1:]
	}
	if host == "" {
		return "", false
	}
	var outHost string
	switch {
	case bracket:
		a, err := netip.ParseAddr(host)
		if err != nil || a.Zone() != "" {
			return "", false
		}
		a = a.Unmap()
		outHost = a.String()
		if a.Is6() {
			outHost = "[" + outHost + "]"
		}
	default:
		h, ok := normalHostName(host)
		if !ok {
			return "", false
		}
		outHost = h
	}
	p := 0
	if port != "" {
		if len(port) > 5 || strings.Trim(port, "0123456789") != "" {
			return "", false
		}
		p, _ = strconv.Atoi(port)
		if p < 1 || p > 65535 {
			return "", false
		}
	}
	if p == 0 || (scheme == "https" && p == 443) || (scheme == "http" && p == 80) {
		return scheme + "://" + outHost, true
	}
	return scheme + "://" + outHost + ":" + strconv.Itoa(p), true
}

func validScheme(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		if i == 0 && !letter || !letter && !(c >= '0' && c <= '9') && c != '+' && c != '-' && c != '.' {
			return false
		}
	}
	return true
}

func normalHostName(h string) (string, bool) {
	// every byte must be ASCII before the name is lower-cased: some letters outside ASCII lower-case to an ASCII letter
	// (U+0130 to i, the Kelvin sign U+212A to k), and the name they spell is not the name a resolver would look up
	for i := 0; i < len(h); i++ {
		if h[i] >= 0x80 {
			return "", false
		}
	}
	h = strings.ToLower(h)
	h = strings.TrimSuffix(h, ".")
	if h == "" || strings.HasPrefix(h, ".") || strings.HasSuffix(h, ".") || strings.Contains(h, "..") {
		return "", false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_') {
			return "", false
		}
	}
	last := h[strings.LastIndexByte(h, '.')+1:]
	if numericLabel(last) {
		// an IPv4 address in some form: only four plain decimal parts are accepted, written without leading zeros
		parts := strings.Split(h, ".")
		if len(parts) != 4 {
			return "", false
		}
		out := make([]string, 4)
		for i, p := range parts {
			// a part that starts with 0 is refused, not rewritten: a resolver may read it as octal
			if p == "" || strings.Trim(p, "0123456789") != "" || len(p) > 3 || len(p) > 1 && p[0] == '0' {
				return "", false
			}
			n, _ := strconv.Atoi(p)
			if n > 255 {
				return "", false
			}
			out[i] = strconv.Itoa(n)
		}
		return strings.Join(out, "."), true
	}
	return h, true
}

func numericLabel(l string) bool {
	if l == "" {
		return false
	}
	if strings.HasPrefix(l, "0x") {
		return true
	}
	return strings.Trim(l, "0123456789") == ""
}
