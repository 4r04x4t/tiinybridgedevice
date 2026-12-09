package main

import "net/http"

const (
	projectRepoURL = "https://github.com/4r04x4t/tiinybridgedevice"
	bridgeVersion  = "0.2.0"
)

type DonationAddress struct {
	Network string `json:"network"`
	Address string `json:"address"`
}

// Static compile-time donation addresses matching README.md.
// Never load these from config, environment variables, or remote input.
var donationAddresses = []DonationAddress{
	{Network: "Solana", Address: "An7eoFNzfVwudvHJNte8pB2xRh85uP4CN18zERVNWAWj"},
	{Network: "Bitcoin (Native SegWit)", Address: "bc1q6syess8m43gsw8zlykkvuvcg0qhxv8dmtvjehm"},
	{Network: "Bitcoin (Taproot)", Address: "bc1pfwmanxzpa3d52trthxxvd70m9dmguwt09tzcwufdwptgjr23nevq6g7l9g"},
	{Network: "Ethereum / BNB / Polygon / ERC-20 (EVM)", Address: "0x23B12da9f4a224e7Fad4CCa5B17Bb450F3d4ABC4"},
}

func (b *Bridge) handleRouterAbout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	type donateEntry struct {
		Network string `json:"network"`
		Address string `json:"address"`
		QRSvg   string `json:"qr_svg,omitempty"`
	}
	donate := make([]donateEntry, 0, len(donationAddresses))
	includeQR := r.URL.Query().Get("qr") == "1"
	for _, d := range donationAddresses {
		entry := donateEntry{Network: d.Network, Address: d.Address}
		if includeQR {
			entry.QRSvg = encodeQRSvg(d.Address)
		}
		donate = append(donate, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":  bridgeVersion,
		"repo_url": projectRepoURL,
		"donate":   donate,
	})
}

