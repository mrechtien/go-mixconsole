// Package network defines the port for connecting the host to the network a
// mixer is reached through.
package network

import "context"

// Wifi describes a Wi-Fi network.
type Wifi struct {
	SSID     string
	Password string // empty for open networks
	Hidden   bool
	// Interface is the Wi-Fi device, e.g. wlan0. Empty lets the adapter
	// choose.
	Interface string
}

// Connector connects the host to a Wi-Fi network.
type Connector interface {
	// Connect makes sure the host is connected to wifi. It returns quickly
	// when the network is already active, so it can be called repeatedly.
	Connect(ctx context.Context, wifi Wifi) error
}
