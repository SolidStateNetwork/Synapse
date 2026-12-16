package hub

import "net"

func (h *Hub) isClosed() bool {
	h.lifecycleMu.Lock()
	closed := h.closed
	h.lifecycleMu.Unlock()
	return closed
}

func (h *Hub) beginBgLocked() bool {
	if h.closed {
		return false
	}
	if h.activeBg == 0 {
		h.idleCh = make(chan struct{})
	}
	h.activeBg++
	return true
}

func (h *Hub) endBgLocked() {
	h.activeBg--
	if h.activeBg == 0 && h.idleCh != nil {
		close(h.idleCh)
		h.idleCh = nil
	}
}

func (h *Hub) beginServe(listener net.Listener) bool {
	h.lifecycleMu.Lock()
	if !h.beginBgLocked() {
		h.lifecycleMu.Unlock()
		if listener != nil {
			_ = listener.Close()
		}
		return false
	}
	if listener != nil {
		if h.listeners == nil {
			h.listeners = make(map[net.Listener]struct{})
		}
		h.listeners[listener] = struct{}{}
	}
	h.lifecycleMu.Unlock()
	return true
}

func (h *Hub) endServe(listener net.Listener) {
	h.lifecycleMu.Lock()
	if listener != nil {
		delete(h.listeners, listener)
	}
	h.endBgLocked()
	h.lifecycleMu.Unlock()
}

func (h *Hub) startConnection(rawConn net.Conn) {
	h.lifecycleMu.Lock()
	if !h.beginBgLocked() {
		h.lifecycleMu.Unlock()
		if rawConn != nil {
			_ = rawConn.Close()
		}
		return
	}
	if rawConn != nil {
		if h.activeConns == nil {
			h.activeConns = make(map[net.Conn]struct{})
		}
		h.activeConns[rawConn] = struct{}{}
	}
	h.lifecycleMu.Unlock()

	go func() {
		defer func() {
			h.lifecycleMu.Lock()
			if rawConn != nil {
				delete(h.activeConns, rawConn)
			}
			h.endBgLocked()
			h.lifecycleMu.Unlock()
		}()
		h.handleConnection(rawConn)
	}()
}

func (h *Hub) startNodeStream(node *ConnectedNode, stream net.Conn) {
	h.lifecycleMu.Lock()
	if !h.beginBgLocked() {
		h.lifecycleMu.Unlock()
		if stream != nil {
			_ = stream.Close()
		}
		return
	}
	if stream != nil {
		if h.activeConns == nil {
			h.activeConns = make(map[net.Conn]struct{})
		}
		h.activeConns[stream] = struct{}{}
	}
	h.lifecycleMu.Unlock()

	go func() {
		defer func() {
			h.lifecycleMu.Lock()
			if stream != nil {
				delete(h.activeConns, stream)
			}
			h.endBgLocked()
			h.lifecycleMu.Unlock()
		}()
		h.handleNodeInitiatedStream(node, stream)
	}()
}

func (h *Hub) startVaultTargetSync(nodeID string) {
	h.lifecycleMu.Lock()
	if !h.beginBgLocked() {
		h.lifecycleMu.Unlock()
		return
	}
	h.lifecycleMu.Unlock()

	go func() {
		defer func() {
			h.lifecycleMu.Lock()
			h.endBgLocked()
			h.lifecycleMu.Unlock()
		}()
		h.syncHealthTargetsFromVaultsToNode(nodeID)
	}()
}

// Wait blocks until all tracked background goroutines spawned by the Hub
// (ServeMTLS, connection handlers, node-initiated stream loops, and vault target syncs) have exited.
func (h *Hub) Wait() {
	h.lifecycleMu.Lock()
	ch := h.idleCh
	h.lifecycleMu.Unlock()
	if ch != nil {
		<-ch
	}
}

// Close initiates deterministic Hub teardown by closing active listeners,
// active connections/streams, and connected Yamux sessions, then blocks until all
// tracked Hub background goroutines have exited. Close is idempotent.
func (h *Hub) Close() error {
	h.lifecycleMu.Lock()
	h.closed = true
	listeners := make([]net.Listener, 0, len(h.listeners))
	for lis := range h.listeners {
		listeners = append(listeners, lis)
	}
	conns := make([]net.Conn, 0, len(h.activeConns))
	for conn := range h.activeConns {
		conns = append(conns, conn)
	}
	h.lifecycleMu.Unlock()

	for _, lis := range listeners {
		_ = lis.Close()
	}

	h.mu.RLock()
	nodes := make([]*ConnectedNode, 0, len(h.nodes))
	for _, n := range h.nodes {
		if n != nil {
			nodes = append(nodes, n)
		}
	}
	h.mu.RUnlock()

	for _, n := range nodes {
		n.mu.Lock()
		if n.telemetryConn != nil {
			_ = n.telemetryConn.Close()
		}
		if n.session != nil {
			_ = n.session.Close()
		}
		n.mu.Unlock()
	}

	for _, conn := range conns {
		_ = conn.Close()
	}

	h.Wait()
	return nil
}
