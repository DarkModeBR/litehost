package hub

import "time"

// SetTunnelTimeout shortens how long OpenTunnel waits for the agent to dial (tests only).
func (h *Hub) SetTunnelTimeout(d time.Duration) { h.tunnelTimeout = d }

// PendingTunnels returns how many tunnels are waiting for their agent (tests only).
func (h *Hub) PendingTunnels() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.tunnels)
}
