package ws

import (
	"time"

	"github.com/gorilla/websocket"
)

// SetWriteWait shortens the data-frame write deadline for a test and returns a
// func that restores the previous value.
func SetWriteWait(d time.Duration) func() {
	prev := writeWait.Swap(int64(d))
	return func() { writeWait.Store(prev) }
}

// SendPendingCommands runs the connect-time delivery of h's pending commands
// for nodeID over conn.
func SendPendingCommands(h *AgentHandler, nodeID string, conn *websocket.Conn) {
	h.sendPendingCommands(nodeID, newConn(conn))
}
