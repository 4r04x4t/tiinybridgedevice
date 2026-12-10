package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// extPlainHTTPWarning is shown on a LAN server reached over plain http.
const extPlainHTTPWarning = "token and traffic readable on the LAN"

// extTarget is a registered server URL that passed the target policy. A LAN
// target carries the exact address the dialer may reach.
type extTarget struct {
	lan    bool
	scheme string
	host   string
	addr   netip.AddrPort
}

func (t extTarget) warning() string {
	if t.lan && t.scheme == "http" {
		return extPlainHTTPWarning
	}
	return ""
}

// extModeAllows reports whether the kill switch lets a network class through.
func extModeAllows(mode extMCPMode, network string) bool {
	switch network {
	case "lan":
		return mode == extMCPLAN || mode == extMCPAll
	case "public":
		return mode == extMCPPublic || mode == extMCPAll
	}
	return false
}

func extInvalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errExtMCPInvalid, fmt.Sprintf(format, args...))
}

// validateExtURL applies the target policy of one network class. It is the
// only SSRF exception of the bridge: a LAN target must be a literal private
// address with an explicit port, and allowPrivate is never used.
func validateExtURL(network, raw string, mode extMCPMode, tiinyHost string) (extTarget, error) {
	if network != "lan" && network != "public" {
		return extTarget{}, extInvalid("network must be lan or public")
	}
	if !extModeAllows(mode, network) {
		return extTarget{}, extInvalid("TIINY_EXT_MCP does not allow %s servers", network)
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return extTarget{}, extInvalid("url must be an absolute http(s) URL without user info")
	}
	if network == "public" {
		return validateExtPublicURL(u)
	}
	return validateExtLANURL(u, tiinyHost)
}

func validateExtPublicURL(u *url.URL) (extTarget, error) {
	if u.Scheme != "https" {
		return extTarget{}, extInvalid("a public server needs https")
	}
	if _, err := validatePublicFetchURL(u.String(), false); err != nil {
		return extTarget{}, extInvalid("public url refused by the SSRF policy")
	}
	return extTarget{scheme: "https", host: u.Hostname()}, nil
}

func validateExtLANURL(u *url.URL, tiinyHost string) (extTarget, error) {
	if u.Scheme != "http" && u.Scheme != "https" {
		return extTarget{}, extInvalid("a LAN server needs http or https")
	}
	port, err := extExplicitPort(u.Port())
	if err != nil {
		return extTarget{}, err
	}
	addr, err := netip.ParseAddr(u.Hostname())
	if err != nil || addr.Zone() != "" {
		return extTarget{}, extInvalid("a LAN server needs a literal IP address")
	}
	addr = addr.Unmap()
	if reason := extLANAddrRefusal(addr, tiinyHost); reason != "" {
		return extTarget{}, extInvalid("LAN address refused: %s", reason)
	}
	return extTarget{lan: true, scheme: u.Scheme, host: addr.String(), addr: netip.AddrPortFrom(addr, port)}, nil
}

// extExplicitPort accepts only a canonical decimal port other than 9891.
func extExplicitPort(raw string) (uint16, error) {
	number, err := strconv.Atoi(raw)
	if raw == "" || err != nil || strconv.Itoa(number) != raw || number < 1 || number > 65535 {
		return 0, extInvalid("a LAN server needs an explicit numeric port")
	}
	if isOpenWebUIBackendPort(raw) {
		return 0, extInvalid("port %s is forbidden", openWebUIPort)
	}
	return uint16(number), nil
}

// extLANAddrRefusal names why a LAN address is refused, or returns "".
func extLANAddrRefusal(addr netip.Addr, tiinyHost string) string {
	switch {
	case addr.IsLoopback(), addr.IsUnspecified(), addr.IsMulticast():
		return "loopback, unspecified or multicast"
	case addr.IsLinkLocalUnicast(), addr.IsLinkLocalMulticast():
		return "link-local"
	case extCGNAT.Contains(addr):
		return "shared address space"
	case !addr.IsPrivate():
		return "not RFC1918 or ULA"
	case isLocalInterfaceIP(net.IP(addr.AsSlice())):
		return "an address of the router"
	case extIsTiinyHost(addr, tiinyHost):
		return "the Tiiny device"
	}
	return ""
}

var extCGNAT = netip.MustParsePrefix("100.64.0.0/10")

// extDeviceHosts returns the current addresses of the Tiiny device (USB,
// Wi-Fi and the active one). startExtMCP sets it; the device can move at
// run time, so the LAN dialer asks again on every dial.
var extDeviceHosts = func() []string { return nil }

// extIsTiinyHost compares addr with every device host: the comma-separated
// tiinyHost list given at start and the current extDeviceHosts. Each may be
// a bare IP, host:port or a URL.
func extIsTiinyHost(addr netip.Addr, tiinyHost string) bool {
	hosts := append(strings.Split(tiinyHost, ","), extDeviceHosts()...)
	for _, host := range hosts {
		if extSameHost(addr, host) {
			return true
		}
	}
	return false
}

func extSameHost(addr netip.Addr, raw string) bool {
	host := strings.TrimSpace(raw)
	if u, err := url.Parse(host); err == nil && u.Host != "" {
		host = u.Host
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	other, err := netip.ParseAddr(strings.Trim(host, "[]"))
	return err == nil && other.Unmap() == addr
}

const extDialTimeout = 5 * time.Second

// newLANPinnedHTTPClient reaches exactly one registered address: the dialer
// ignores the address the request names, no proxy is used, connections are
// not kept and a redirect is returned to the caller instead of followed.
func newLANPinnedHTTPClient(timeout time.Duration, target netip.AddrPort) *http.Client {
	dialer := &net.Dialer{Timeout: extDialTimeout}
	transport := &http.Transport{
		Proxy:                  nil,
		DisableKeepAlives:      true,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  timeout,
		MaxResponseHeaderBytes: 16 * 1024,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			if isOpenWebUIBackendPort(strconv.Itoa(int(target.Port()))) {
				return nil, errors.New("port 9891 is forbidden")
			}
			if extIsTiinyHost(target.Addr(), "") {
				return nil, errors.New("the Tiiny device is not an external MCP server")
			}
			return dialOutbound(ctx, dialer, "tcp", target.String())
		},
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// newExtPublicHTTPClient uses the SSRF-checked transport pinned to the
// registered host. Redirects are returned, not followed; the client code
// treats any 3xx as an error.
func newExtPublicHTTPClient(timeout time.Duration, host string) *http.Client {
	client := newPinnedHostHTTPClient(timeout, host, false)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client
}

// extMCPClientFor builds the HTTP client for one registered server. Tests
// replace it to reach a fake on loopback; validation is never loosened.
var extMCPClientFor = func(s extServerEntry) *http.Client {
	timeout := time.Duration(s.TimeoutSec) * time.Second
	if s.target.lan {
		return newLANPinnedHTTPClient(timeout, s.target.addr)
	}
	return newExtPublicHTTPClient(timeout, s.target.host)
}
