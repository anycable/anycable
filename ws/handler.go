package ws

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/anycable/anycable-go/server"
	"github.com/anycable/anycable-go/version"
	"github.com/gorilla/websocket"
)

type sessionHandler = func(conn *websocket.Conn, info *server.RequestInfo, callback func()) error

// WebsocketHandler generate a new http handler for WebSocket connections
func WebsocketHandler(subprotocols []string, headersExtractor server.HeadersExtractor, config *Config, l *slog.Logger, sessionHandler sessionHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := l.With("context", "ws")

		upgrader := websocket.Upgrader{
			CheckOrigin:       CheckOrigin(config.AllowedOrigins),
			Subprotocols:      subprotocols,
			ReadBufferSize:    config.ReadBufferSize,
			WriteBufferSize:   config.WriteBufferSize,
			EnableCompression: config.EnableCompression,
		}

		rheader := map[string][]string{"X-AnyCable-Version": {version.Version()}}
		wsc, err := upgrader.Upgrade(w, r, rheader)
		if err != nil {
			ctx.Debug("WebSocket connection upgrade failed", "error", err)
			return
		}

		info := server.NewRequestInfo(r, headersExtractor)

		wsc.SetReadLimit(config.MaxMessageSize)

		if config.EnableCompression {
			wsc.EnableWriteCompression(true)
		}

		reqCtx := ctx.With("request_id", info.RequestID)

		clientSubprotocol := r.Header.Get("Sec-Websocket-Protocol")

		if wsc.Subprotocol() == "" && clientSubprotocol != "" {
			reqCtx.Debug("no subprotocol negotiated", "client", clientSubprotocol, "server", subprotocols)
		}

		// Separate goroutine for better GC of caller's data.
		go func() {
			serr := sessionHandler(wsc, info, func() {})

			if serr != nil {
				reqCtx.Error("WebSocket session failed", "error", serr)
				return
			}
		}()
	})
}

func CheckOrigin(origins string) func(r *http.Request) bool {
	if origins == "" {
		return func(r *http.Request) bool { return true }
	}

	hosts := strings.Split(origins, ",")

	return func(r *http.Request) bool {
		return server.OriginAllowed(r.Header.Get("Origin"), hosts)
	}
}
