package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/eringen/projengine/internal/auth"
	"github.com/eringen/projengine/internal/workspace"
	"github.com/labstack/echo/v4"
)

const (
	wsCloseAuthExpired websocket.StatusCode = 4401
	wsCloseForbidden   websocket.StatusCode = 4403
	wsMaxPerUser                            = 8
	wsMaxTotal                              = 128
	wsPingInterval                          = 25 * time.Second
)

type wsClient struct {
	userID    int64
	token     string
	tokenHash string
	conn      *websocket.Conn
	send      chan []byte
	cancel    context.CancelFunc
}

type WSHub struct {
	store      *auth.Store
	seq        atomic.Uint64
	mu         sync.Mutex
	clients    map[*wsClient]struct{}
	userCounts map[int64]int
}

func (h *WSHub) nextNotice(prefix string) []byte {
	n := h.seq.Add(1)
	return wsNoticeJSON(fmt.Sprintf("%s-%d", prefix, n))
}

func NewWSHub(store *auth.Store) *WSHub {
	return &WSHub{
		store:      store,
		clients:    map[*wsClient]struct{}{},
		userCounts: map[int64]int{},
	}
}

func (h *WSHub) add(c *wsClient) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.clients) >= wsMaxTotal || h.userCounts[c.userID] >= wsMaxPerUser {
		return false
	}
	h.clients[c] = struct{}{}
	h.userCounts[c.userID]++
	return true
}

func (h *WSHub) remove(c *wsClient) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.clients[c]; !ok {
		return
	}
	delete(h.clients, c)
	if h.userCounts[c.userID] <= 1 {
		delete(h.userCounts, c.userID)
	} else {
		h.userCounts[c.userID]--
	}
	c.cancel()
}

func (h *WSHub) snapshotClients() []*wsClient {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]*wsClient, 0, len(h.clients))
	for c := range h.clients {
		out = append(out, c)
	}
	return out
}

func wsNoticeJSON(content string) []byte {
	b, _ := json.Marshal(struct {
		Receiver string `json:"receiver"`
		Op       string `json:"op"`
		Content  string `json:"content"`
	}{
		Receiver: "ws-signal",
		Op:       "text",
		Content:  content,
	})
	return b
}

func enqueue(c *wsClient, payload []byte) {
	select {
	case c.send <- payload:
	default:
		// Coalesce bursts: drop oldest unread notice and enqueue latest.
		select {
		case <-c.send:
		default:
		}
		select {
		case c.send <- payload:
		default:
		}
	}
}

func changedSystems(prev, next workspace.Snapshot) (systems map[string]bool, commitsChanged bool, global bool) {
	systems = map[string]bool{}
	if prev.DirectoryRevision() != next.DirectoryRevision() || prev.Available != next.Available || prev.SyncState != next.SyncState || prev.Source != next.Source || prev.CheckoutBehind != next.CheckoutBehind {
		global = true
	}
	if len(prev.Commits) != len(next.Commits) {
		commitsChanged = true
	} else {
		for i := range prev.Commits {
			if prev.Commits[i].Hash != next.Commits[i].Hash {
				commitsChanged = true
				break
			}
		}
	}
	prevMap := make(map[string]workspace.Task, len(prev.Tasks))
	for _, t := range prev.Tasks {
		prevMap[t.ID] = t
	}
	nextMap := make(map[string]workspace.Task, len(next.Tasks))
	for _, t := range next.Tasks {
		nextMap[t.ID] = t
		old, ok := prevMap[t.ID]
		if !ok || old.State != t.State || old.Revision != t.Revision || old.System != t.System {
			systems[t.System] = true
			if ok && old.System != t.System {
				systems[old.System] = true
			}
		}
	}
	for id, old := range prevMap {
		if _, ok := nextMap[id]; !ok {
			systems[old.System] = true
		}
	}
	return systems, commitsChanged, global
}

func (h *WSHub) NotifySnapshotChange(prev, next workspace.Snapshot) {
	if h == nil || h.store == nil {
		return
	}
	clients := h.snapshotClients()
	if len(clients) == 0 {
		return
	}
	changed, commitsChanged, global := changedSystems(prev, next)
	if !global && !commitsChanged && len(changed) == 0 {
		return
	}
	payload := h.nextNotice("u")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, c := range clients {
		perms, _, err := h.store.LookupSession(ctx, c.token)
		if err != nil {
			_ = c.conn.Close(wsCloseAuthExpired, "session expired")
			h.remove(c)
			continue
		}
		deliver := global || (commitsChanged && (perms.User.IsAdmin || perms.AllProjects))
		if !deliver {
			for sys := range changed {
				if perms.CanViewProject(sys) {
					deliver = true
					break
				}
			}
		}
		if deliver {
			enqueue(c, payload)
		}
	}
}

func (h *WSHub) NotifyPublish(systems []string, adminOnly bool) {
	if h == nil || h.store == nil {
		return
	}
	if !adminOnly && len(systems) == 0 {
		return
	}
	payload := h.nextNotice("pub")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, c := range h.snapshotClients() {
		perms, _, err := h.store.LookupSession(ctx, c.token)
		if err != nil {
			_ = c.conn.Close(wsCloseAuthExpired, "session expired")
			h.remove(c)
			continue
		}
		deliver := perms.User.IsAdmin || (!adminOnly && perms.AllProjects)
		if !deliver && !adminOnly {
			for _, sys := range systems {
				if perms.CanViewProject(sys) {
					deliver = true
					break
				}
			}
		}
		if deliver {
			enqueue(c, payload)
		}
	}
}

func (h *WSHub) RevalidateUser(userID int64) {
	if h == nil || h.store == nil {
		return
	}
	payload := h.nextNotice("perm")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, c := range h.snapshotClients() {
		if c.userID != userID {
			continue
		}
		if _, _, err := h.store.LookupSession(ctx, c.token); err != nil {
			_ = c.conn.Close(wsCloseAuthExpired, "session expired")
			h.remove(c)
			continue
		}
		enqueue(c, payload)
	}
}

func (h *WSHub) RevalidateAll() {
	if h == nil || h.store == nil {
		return
	}
	payload := h.nextNotice("perm")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, c := range h.snapshotClients() {
		if _, _, err := h.store.LookupSession(ctx, c.token); err != nil {
			_ = c.conn.Close(wsCloseAuthExpired, "session expired")
			h.remove(c)
			continue
		}
		enqueue(c, payload)
	}
}

func (h *WSHub) DisconnectSession(tokenHash string) {
	if h == nil {
		return
	}
	for _, c := range h.snapshotClients() {
		if c.tokenHash == tokenHash {
			_ = c.conn.Close(wsCloseAuthExpired, "signed out")
			h.remove(c)
		}
	}
}

func (h *WSHub) DisconnectUser(userID int64) {
	if h == nil {
		return
	}
	for _, c := range h.snapshotClients() {
		if c.userID == userID {
			_ = c.conn.Close(wsCloseAuthExpired, "access revoked")
			h.remove(c)
		}
	}
}

func (h *WSHub) CloseAll() {
	if h == nil {
		return
	}
	for _, c := range h.snapshotClients() {
		_ = c.conn.Close(websocket.StatusGoingAway, "server shutting down")
		h.remove(c)
	}
}

func (h *WSHub) Handle(publicOrigin *url.URL, watcher *workspace.Watcher) echo.HandlerFunc {
	return func(c echo.Context) error {
		if !sameOriginRequest(c.Request(), publicOrigin) {
			return c.String(http.StatusForbidden, "Same-origin WebSocket connection required")
		}
		perms, sess, token, ok := authenticateRequest(c, h.store)
		if !ok {
			return c.String(http.StatusUnauthorized, "Sign in required")
		}
		// Pre-check limits before upgrading so rejected clients receive HTTP 429.
		h.mu.Lock()
		full := len(h.clients) >= wsMaxTotal || h.userCounts[perms.User.ID] >= wsMaxPerUser
		h.mu.Unlock()
		if full {
			return c.String(http.StatusTooManyRequests, "Too many open live connections")
		}

		// Exact origin check already performed above against publicOrigin / request host.
		conn, err := websocket.Accept(c.Response().Writer, c.Request(), &websocket.AcceptOptions{
			InsecureSkipVerify: true,
		})
		if err != nil {
			return nil
		}

		ctx, cancel := context.WithCancel(c.Request().Context())
		client := &wsClient{
			userID:    perms.User.ID,
			token:     token,
			tokenHash: sess.TokenHash,
			conn:      conn,
			send:      make(chan []byte, 4),
			cancel:    cancel,
		}
		if !h.add(client) {
			cancel()
			_ = conn.Close(websocket.StatusPolicyViolation, "connection limit reached")
			return nil
		}
		defer func() {
			h.remove(client)
			_ = conn.Close(websocket.StatusNormalClosure, "")
		}()

		// Register before comparing so a change between initial HTML and the
		// socket opening cannot strand a stale view until the next task edit.
		if rev := c.QueryParam("revision"); rev != "" && rev != watcher.Snapshot().Revision {
			enqueue(client, h.nextNotice("catchup"))
		}
		// Drain client frames so control/close frames are processed cleanly.
		readDone := make(chan struct{})
		go func() {
			defer close(readDone)
			conn.SetReadLimit(4096)
			for {
				if _, _, err := conn.Read(ctx); err != nil {
					cancel()
					return
				}
			}
		}()

		ticker := time.NewTicker(wsPingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				<-readDone
				return nil
			case payload := <-client.send:
				wctx, wcancel := context.WithTimeout(ctx, 5*time.Second)
				err := conn.Write(wctx, websocket.MessageText, payload)
				wcancel()
				if err != nil {
					cancel()
					<-readDone
					return nil
				}
			case <-ticker.C:
				pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
				if _, _, err := h.store.LookupSession(pctx, client.token); err != nil {
					pcancel()
					_ = conn.Close(wsCloseAuthExpired, "session expired")
					cancel()
					<-readDone
					return nil
				}
				err := conn.Ping(pctx)
				pcancel()
				if err != nil {
					cancel()
					<-readDone
					return nil
				}
			}
		}
	}
}
