package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DiscoveredDevice describes a reachable (or configured) Tiiny device on USB, Wi-Fi, or LAN.
type DiscoveredDevice struct {
	IP         string `json:"ip"`
	Transport  string `json:"transport"`
	DeviceID   string `json:"device_id,omitempty"`
	DeviceName string `json:"device_name,omitempty"`
	UserName   string `json:"user_name,omitempty"`
	DataState  string `json:"data_state,omitempty"`
	Reachable  bool   `json:"reachable"`
	// Trusted is true only for the configured device address and for the peer
	// of a directly connected USB /30 link. Only trusted devices may be
	// selected automatically; the others are listed for the admin to choose.
	Trusted bool `json:"trusted"`
}

type candidateIP struct {
	ip        string
	transport string
	trusted   bool
}

// usbSlash30Peer returns the peer IPv4 address if ipNet is a /30 point-to-point USB subnet.
func usbSlash30Peer(ipNet *net.IPNet) string {
	ones, bits := ipNet.Mask.Size()
	if bits != 32 || ones != 30 {
		return ""
	}
	v4 := ipNet.IP.To4()
	if v4 == nil {
		return ""
	}
	peer := make(net.IP, 4)
	copy(peer, v4)
	switch v4[3] & 3 {
	case 1:
		peer[3] = (v4[3] &^ 3) | 2
	case 2:
		peer[3] = (v4[3] &^ 3) | 1
	default:
		return ""
	}
	return peer.String()
}

func isUSBInterfaceName(name string) bool {
	l := strings.ToLower(name)
	return strings.HasPrefix(l, "usb") ||
		strings.HasPrefix(l, "rndis") ||
		strings.HasPrefix(l, "enx") ||
		l == "eth1"
}

func collectUSBPeerCandidates() []candidateIP {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []candidateIP
	for _, ifc := range ifaces {
		if (ifc.Flags&net.FlagUp) == 0 || (ifc.Flags&net.FlagLoopback) != 0 || !isUSBInterfaceName(ifc.Name) {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipNet, ok := a.(*net.IPNet); ok {
				if peer := usbSlash30Peer(ipNet); peer != "" {
					out = append(out, candidateIP{ip: peer, transport: "usb"})
				}
			}
		}
	}
	return out
}

func probeUDPDiscovery(timeout time.Duration) []candidateIP {
	conn, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return nil
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))

	bcast := &net.UDPAddr{IP: net.IPv4bcast, Port: 39217}
	_, _ = conn.WriteTo([]byte("GADGET_DISCOVER_V1"), bcast)
	_, _ = conn.WriteTo([]byte(`{"type":"discover"}`), bcast)

	var out []candidateIP
	buf := make([]byte, 2048)
	for {
		_, addr, err := conn.ReadFrom(buf)
		if err != nil {
			break
		}
		if ua, ok := addr.(*net.UDPAddr); ok && ua.IP != nil {
			out = append(out, candidateIP{ip: ua.IP.String(), transport: "lan"})
		}
	}
	return out
}

func probeTiinyMetadata(ctx context.Context, client *http.Client, ip, transport string) DiscoveredDevice {
	dev := DiscoveredDevice{IP: ip, Transport: transport}
	pCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()

	// A configured address may carry its own port; the metadata service
	// still lives on :39218 of the same host.
	metaHost := ip
	if host, _, splitErr := net.SplitHostPort(ip); splitErr == nil {
		metaHost = host
	}
	req, err := http.NewRequestWithContext(pCtx, http.MethodGet, "http://"+net.JoinHostPort(metaHost, "39218")+"/device.json", nil)
	if err == nil {
		if resp, err := client.Do(req); err == nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
			_ = resp.Body.Close()
			if resp.StatusCode < 500 {
				dev.Reachable = true
				var parsed map[string]any
				if json.Unmarshal(body, &parsed) == nil {
					if s, ok := parsed["device_id"].(string); ok {
						dev.DeviceID = s
					}
					if s, ok := parsed["data_state"].(string); ok {
						dev.DataState = s
					}
					if ui, ok := parsed["user_info"].(map[string]any); ok {
						if s, ok := ui["device_name"].(string); ok {
							dev.DeviceName = s
						}
						if s, ok := ui["user_name"].(string); ok {
							dev.UserName = s
						}
					}
				}
				return dev
			}
		}
	}

	// Fallback: probe port 80 /v1/models when :39218 is firewalled.
	req80, err := http.NewRequestWithContext(pCtx, http.MethodGet, "http://"+ip+"/v1/models", nil)
	if err != nil {
		return dev
	}
	req80.Host = "openai.api.tiiny"
	if resp, err := client.Do(req80); err == nil {
		_ = resp.Body.Close()
		dev.Reachable = resp.StatusCode < 500
	}
	return dev
}

// buildDiscoveryCandidates lists the addresses to probe, first occurrence wins.
// Only the configured device address and peers of a directly connected USB /30
// link are trusted. Well-known defaults and hosts that answered the UDP
// broadcast are not: any machine on the LAN can answer that broadcast.
func buildDiscoveryCandidates(cfgDev, cfgWifi string, usbPeers, udpReplies []candidateIP) []candidateIP {
	seen := map[string]bool{}
	var candidates []candidateIP
	add := func(ip, transport string, trusted bool) {
		ip = strings.TrimSpace(ip)
		if ip == "" || seen[ip] {
			return
		}
		seen[ip] = true
		candidates = append(candidates, candidateIP{ip: ip, transport: transport, trusted: trusted})
	}
	add(cfgDev, "usb", true)
	for _, c := range usbPeers {
		add(c.ip, c.transport, true)
	}
	add("172.27.3.45", "usb", false)
	add("172.29.41.121", "usb", false)
	add(cfgWifi, "wifi", false)
	for _, c := range udpReplies {
		add(c.ip, c.transport, false)
	}
	return candidates
}

// pickAutoSelectableDevice returns the first reachable, trusted USB device.
func pickAutoSelectableDevice(devices []DiscoveredDevice) (DiscoveredDevice, bool) {
	for _, dev := range devices {
		if dev.Reachable && dev.Trusted && dev.Transport == "usb" {
			return dev, true
		}
	}
	return DiscoveredDevice{}, false
}

// discoveryCandidates lists the addresses discoverTiinyDevices probes. It is
// a variable so that tests can keep discovery away from the host's
// interfaces, the UDP broadcast and the well-known device addresses.
var discoveryCandidates = func(cfgDev, cfgWifi string) []candidateIP {
	return buildDiscoveryCandidates(cfgDev, cfgWifi, collectUSBPeerCandidates(), probeUDPDiscovery(450*time.Millisecond))
}

func (b *Bridge) discoverTiinyDevices(ctx context.Context) []DiscoveredDevice {
	b.state.mu.RLock()
	cfgDev, cfgWifi := b.cfg.DeviceIP, b.cfg.WifiIP
	b.state.mu.RUnlock()

	candidates := discoveryCandidates(cfgDev, cfgWifi)

	var results []DiscoveredDevice
	for _, c := range candidates {
		dev := probeTiinyMetadata(ctx, b.httpClient, c.ip, c.transport)
		dev.Trusted = c.trusted
		if dev.Reachable || c.ip == cfgDev || c.ip == cfgWifi {
			results = append(results, dev)
		}
	}

	b.state.mu.Lock()
	b.state.devices = results
	b.state.mu.Unlock()
	return results
}

func (b *Bridge) applyDiscoveredDevice(ip, transport string) error {
	u, err := url.Parse("http://" + ip)
	if err != nil {
		return err
	}
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	if transport == "wifi" {
		b.wifiURL = u
		b.cfg.WifiIP = ip
		b.state.wifiReachable = true
		b.state.activeTransport = "wifi"
	} else {
		b.deviceURL = u
		b.cfg.DeviceIP = ip
		b.state.usbReachable = true
		b.state.activeTransport = "usb"
	}
	return nil
}
