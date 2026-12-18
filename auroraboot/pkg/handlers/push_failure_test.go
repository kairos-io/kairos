package handlers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kairos-io/kairos/auroraboot/pkg/handlers"
	"github.com/kairos-io/kairos/auroraboot/pkg/store"
	"github.com/kairos-io/kairos/auroraboot/pkg/ws"
	"github.com/labstack/echo/v4"
)

// registerDeadConn registers nodeID in hub with a WebSocket connection that is
// already closed, so IsOnline reports the node online while every write to it
// fails: the window between a node dropping and its read loop unregistering it.
func registerDeadConn(hub *ws.Hub, nodeID string) {
	GinkgoHelper()
	registered := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		_ = conn.Close()
		hub.Register(nodeID, conn)
		close(registered)
	}))
	DeferCleanup(srv.Close)
	agent, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(agent.Close)
	Eventually(registered, 5*time.Second).Should(BeClosed())
	Expect(hub.IsOnline(nodeID)).To(BeTrue())
}

var _ = Describe("a WebSocket push that fails to write", func() {
	var (
		ns  *fakeNodeStore
		cs  *fakeCommandStore
		hub *ws.Hub
	)

	BeforeEach(func() {
		ns = &fakeNodeStore{nodes: []*store.ManagedNode{{ID: "node-1"}}}
		cs = &fakeCommandStore{}
		hub = ws.NewHub()
		registerDeadConn(hub, "node-1")
	})

	It("PushCommand puts the command back to Pending for the next poll", func() {
		cs.cmds = []*store.NodeCommand{
			{ID: "cmd-1", ManagedNodeID: "node-1", Command: "upgrade", Phase: store.CommandPending},
		}
		handlers.NewCommandHandler(cs, ns, hub, nil, nil).PushCommand(context.Background(), cs.cmds[0])

		Expect(cs.cmds[0].Phase).To(Equal(store.CommandPending))
		Expect(cs.cmds[0].DeliveredAt).To(BeNil())
		pending, err := cs.GetPending(context.Background(), "node-1")
		Expect(err).NotTo(HaveOccurred())
		Expect(pending).To(HaveLen(1))
	})

	It("PushCommand does not re-anchor the reset budget of a reset the node never got", func() {
		ns.nodes[0].ResetState = store.ResetStatePending
		cs.cmds = []*store.NodeCommand{
			{ID: "cmd-1", ManagedNodeID: "node-1", Command: store.CmdReset, Phase: store.CommandPending},
		}
		handlers.NewCommandHandler(cs, ns, hub, nil, nil).PushCommand(context.Background(), cs.cmds[0])

		Expect(ns.stampResetProgressCalls).To(BeZero())
		Expect(ns.nodes[0].ResetProgressAt).To(BeNil())
		Expect(cs.cmds[0].Phase).To(Equal(store.CommandPending))
	})

	It("Decommission puts the unregister command back to Pending", func() {
		e := echo.New()
		h := handlers.NewNodeHandler(ns, cs, &fakeGroupStore{}, hub, "reg-token", "http://localhost:8080")
		req := httptest.NewRequest(http.MethodPost, "/api/v1/nodes/node-1/decommission", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		c.SetParamNames("nodeID")
		c.SetParamValues("node-1")
		Expect(h.Decommission(c)).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusOK))

		var resp map[string]any
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
		Expect(cs.cmds).To(HaveLen(1))
		Expect(resp["commandID"]).To(Equal(cs.cmds[0].ID))
		Expect(cs.cmds[0].Phase).To(Equal(store.CommandPending))
	})
})
