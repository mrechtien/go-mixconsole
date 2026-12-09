package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mrechtien/mixgo/internal/config"
	"github.com/mrechtien/mixgo/internal/network"
)

// fakeConnector fails the first failures calls.
type fakeConnector struct {
	failures int
	calls    []network.Wifi
}

func (f *fakeConnector) Connect(_ context.Context, wifi network.Wifi) error {
	f.calls = append(f.calls, wifi)
	if len(f.calls) <= f.failures {
		return errors.New("No network with SSID found")
	}
	return nil
}

// probeMixer is a fakeMixer that can be probed.
type probeMixer struct {
	fakeMixer
	failures int
	probes   int
}

func (p *probeMixer) Probe(ctx context.Context) error {
	p.probes++
	if _, ok := ctx.Deadline(); !ok {
		return errors.New("probe without deadline")
	}
	if p.probes <= p.failures {
		return errors.New("dial: connection refused")
	}
	return nil
}

var stageWifi = config.Network{SSID: "DOTQ", Password: "secret123", Hidden: true, Interface: "wlan0"}

func TestAwaitNetworkRetriesUntilMixerAnswers(t *testing.T) {
	connector := &fakeConnector{failures: 2}
	mix := &probeMixer{failures: 1}

	err := awaitNetwork(context.Background(), stageWifi, connector, mix, time.Millisecond, testLogger())
	if err != nil {
		t.Fatalf("awaitNetwork() error = %v", err)
	}
	// Two failed connects, one failed probe, then success: Wi-Fi is
	// checked again on every attempt.
	if len(connector.calls) != 4 || mix.probes != 2 {
		t.Fatalf("connects = %d, probes = %d; want 4 and 2", len(connector.calls), mix.probes)
	}
	want := network.Wifi{SSID: "DOTQ", Password: "secret123", Hidden: true, Interface: "wlan0"}
	if connector.calls[0] != want {
		t.Fatalf("wifi = %+v, want %+v", connector.calls[0], want)
	}
}

func TestAwaitNetworkWithoutProber(t *testing.T) {
	connector := &fakeConnector{}
	if err := awaitNetwork(context.Background(), stageWifi, connector, &fakeMixer{}, time.Millisecond, testLogger()); err != nil {
		t.Fatalf("awaitNetwork() error = %v", err)
	}
	if len(connector.calls) != 1 {
		t.Fatalf("connects = %d, want 1", len(connector.calls))
	}
}

func TestAwaitNetworkTimeout(t *testing.T) {
	cfg := stageWifi
	cfg.Timeout = config.Duration(20 * time.Millisecond)
	connector := &fakeConnector{failures: 1 << 30}

	err := awaitNetwork(context.Background(), cfg, connector, &fakeMixer{}, time.Millisecond, testLogger())
	if err == nil || !strings.Contains(err.Error(), "not ready within 20ms") || !strings.Contains(err.Error(), "No network") {
		t.Fatalf("error = %v, want timeout with last error", err)
	}
}

func TestAwaitNetworkCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	connector := &fakeConnector{failures: 1 << 30}
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	err := awaitNetwork(ctx, stageWifi, connector, &fakeMixer{}, time.Millisecond, testLogger())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}
