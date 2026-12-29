package ws

import "time"

// SetTicker replaces the ping timer of connections made from now on.
func SetTicker(h *Hub, ticker func(time.Duration) (<-chan time.Time, func())) { h.ticker = ticker }
