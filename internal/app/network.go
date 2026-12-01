package app

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/mrechtien/mixgo/internal/config"
	"github.com/mrechtien/mixgo/internal/mixer"
	"github.com/mrechtien/mixgo/internal/network"
)

const (
	networkRetryDelay = 3 * time.Second
	probeTimeout      = 3 * time.Second
	// networkWarnEvery limits warnings while waiting; other attempts are
	// logged at debug level.
	networkWarnEvery = 10
)

// awaitNetwork connects to the configured Wi-Fi network and waits until the
// mixer answers, retrying both until they succeed, ctx is cancelled or the
// configured timeout expires. Wi-Fi is checked on every attempt, so a
// connection lost while waiting for the mixer is re-established.
func awaitNetwork(ctx context.Context, cfg config.Network, connector network.Connector, mix mixer.Mixer, retryDelay time.Duration, log *slog.Logger) error {
	waitCtx := ctx
	if timeout := time.Duration(cfg.Timeout); timeout > 0 {
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	wifi := network.Wifi{SSID: cfg.SSID, Password: cfg.Password, Hidden: cfg.Hidden, Interface: cfg.Interface}
	prober, _ := mix.(mixer.Prober)

	log.Info("waiting for network", "ssid", cfg.SSID, "mixer", mix.Name())
	start := time.Now()
	for attempt := 1; ; attempt++ {
		err := connector.Connect(waitCtx, wifi)
		if err == nil && prober != nil {
			probeCtx, cancel := context.WithTimeout(waitCtx, probeTimeout)
			if err = prober.Probe(probeCtx); err != nil {
				err = fmt.Errorf("mixer not reachable: %w", err)
			}
			cancel()
		}
		if err == nil {
			log.Info("network ready", "ssid", cfg.SSID, "after", time.Since(start).Round(time.Second))
			return nil
		}

		if waitCtx.Err() != nil {
			return stopped(ctx, cfg, err)
		}
		if attempt == 1 || attempt%networkWarnEvery == 0 {
			log.Warn("network not ready, retrying", "attempt", attempt, "error", err)
		} else {
			log.Debug("network not ready, retrying", "attempt", attempt, "error", err)
		}

		select {
		case <-waitCtx.Done():
			return stopped(ctx, cfg, err)
		case <-time.After(retryDelay):
		}
	}
}

// stopped returns the reason the wait ended: shutdown, or the timeout.
func stopped(ctx context.Context, cfg config.Network, lastErr error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("network not ready within %s: %w", time.Duration(cfg.Timeout), lastErr)
}
