package pusher

import (
	"context"
	"crypto/md5" // #nosec G501
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anycable/anycable-go/broadcast"
	"github.com/anycable/anycable-go/broker"
	"github.com/anycable/anycable-go/common"
	"github.com/anycable/anycable-go/server"
	"github.com/anycable/anycable-go/utils"
)

// authTimestampGracePeriod is the maximum allowed difference between the request's
// auth_timestamp and the server's current time, in seconds (matches Pusher's REST API spec).
const authTimestampGracePeriod = 600

// Server manages the Pusher HTTP API server
type Server struct {
	server *server.HTTPServer
	api    *RestAPI
	conf   *Config

	log    *slog.Logger
	closed bool
	mu     sync.Mutex
}

// NewServer creates a new Pusher API server with the given configuration
func NewServer(h broadcast.Handler, b broker.Broker, c *Config, l *slog.Logger) *Server {
	api := NewRestAPI(h, b, c, l)

	return &Server{
		api:  api,
		conf: c,
		log:  l.With("context", "pusher"),
	}
}

// Start initializes the HTTP server and registers handlers
func (s *Server) Start() error {
	srv, err := server.ForPort(strconv.Itoa(s.conf.APIPort))
	if err != nil {
		return fmt.Errorf("failed to initialize Pusher API server: %w", err)
	}

	s.server = srv

	// Register handler
	apiPath := fmt.Sprintf("/apps/%s/*", s.conf.AppID)
	s.server.SetupHandler(apiPath, http.HandlerFunc(s.api.Handler))

	return nil
}

// Run starts the HTTP server (blocking)
func (s *Server) Run() error {
	if s.server == nil {
		return fmt.Errorf("server not initialized, call Start() first")
	}

	apiPath := fmt.Sprintf("/apps/%s/*", s.conf.AppID)
	s.log.Info(fmt.Sprintf("Handle Pusher API requests at %s%s", s.server.Address(), apiPath))

	if err := s.server.StartAndAnnounce("Pusher API server"); err != nil {
		if !s.server.Stopped() {
			return fmt.Errorf("Pusher API server at %s stopped: %v", s.server.Address(), err)
		}
	}

	return nil
}

// Shutdown gracefully stops the Pusher API server
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return nil
	}

	s.closed = true

	if s.server != nil {
		return s.server.Shutdown(ctx)
	}

	return nil
}

// Address returns the server address (for testing/logging)
func (s *Server) Address() string {
	if s.server != nil {
		return s.server.Address()
	}
	return ""
}

type RestAPI struct {
	conf     *Config
	verifier *Verifier
	log      *slog.Logger
	handler  broadcast.Handler
	broker   broker.Broker

	enableCORS   bool
	allowedHosts []string
}

var channelUsersPathPattern = regexp.MustCompile(`/channels/([^/]+)/users$`)

type PusherEvent struct {
	Name     string   `json:"name"`
	Data     string   `json:"data"`
	Channels []string `json:"channels,omitempty"`
	Channel  string   `json:"channel,omitempty"`
	SocketID string   `json:"socket_id,omitempty"`
	Info     string   `json:"info,omitempty"`
}

type PusherBroadcast struct {
	Event string `json:"event"`
	Data  string `json:"data"`
}

func NewRestAPI(h broadcast.Handler, b broker.Broker, c *Config, l *slog.Logger) *RestAPI {
	verifier := NewVerifier(c.AppKey, c.Secret)
	api := &RestAPI{handler: h, broker: b, verifier: verifier, conf: c, log: l}

	if api.conf.AddCORSHeaders {
		api.enableCORS = true
		if api.conf.CORSHosts != "" {
			api.allowedHosts = strings.Split(api.conf.CORSHosts, ",")
		} else {
			api.allowedHosts = []string{}
		}
	}

	return api
}

func (api *RestAPI) Handler(w http.ResponseWriter, r *http.Request) {
	if api.enableCORS {
		server.WriteCORSHeaders(w, r, api.allowedHosts)

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusOK)
			return
		}
	}

	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		api.log.Debug("invalid request method", "method", r.Method)
		w.WriteHeader(http.StatusUnprocessableEntity)
		return
	}

	// See https://pusher.com/docs/channels/library_auth_reference/rest-api/#worked-authentication-example
	path := r.URL.Path
	queryParams := r.URL.Query()
	key := queryParams.Get("auth_key")
	authTimestamp := queryParams.Get("auth_timestamp")
	authVersion := queryParams.Get("auth_version")
	signature := queryParams.Get("auth_signature")

	ts, err := strconv.ParseInt(authTimestamp, 10, 64)
	if err != nil {
		api.log.Debug("invalid auth_timestamp", "timestamp", authTimestamp)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	if delta := time.Now().Unix() - ts; delta > authTimestampGracePeriod || delta < -authTimestampGracePeriod {
		api.log.Debug("auth_timestamp out of range", "timestamp", authTimestamp, "delta", delta)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	var stringToSign string
	var body []byte

	bodyMD5 := queryParams.Get("body_md5")

	if r.Method == http.MethodPost {
		stringToSign = "POST\n" +
			path + "\n" +
			"auth_key=" + key +
			"&auth_timestamp=" + authTimestamp +
			"&auth_version=" + authVersion +
			"&body_md5=" + bodyMD5
	} else {
		stringToSign = "GET\n" +
			path + "\n" +
			"auth_key=" + key +
			"&auth_timestamp=" + authTimestamp +
			"&auth_version=" + authVersion
	}

	// Verify the signature before reading the body: body_md5 is a part of the signed string,
	// so we can authenticate the request without materializing the body
	if !api.verifier.Verify(stringToSign, signature) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, api.conf.MaxBodySize)

		body, err = io.ReadAll(r.Body)
		if err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				api.log.Debug("request body is too large", "limit", maxBytesErr.Limit)
				w.WriteHeader(http.StatusRequestEntityTooLarge)
				return
			}

			api.log.Error("failed to read request body")
			w.WriteHeader(http.StatusUnprocessableEntity)
			return
		}

		actualMD5 := fmt.Sprintf("%x", md5.Sum(body)) // #nosec G401
		if actualMD5 != bodyMD5 {
			api.log.Debug("body_md5 mismatch", "expected", bodyMD5, "actual", actualMD5)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
	}

	switch r.Method {
	case http.MethodPost:
		switch strings.TrimPrefix(path, "/apps/"+api.conf.AppID) {
		case "/events":
			api.handleEvents(w, body)
		case "/batch_events":
			api.handleBatchEvents(w, body)
		default:
			api.log.Debug("unsupported path", "path", path)
			w.WriteHeader(http.StatusNotFound)
		}
	case http.MethodGet:
		api.handleGetUsers(w, r)
	}
}

func (api *RestAPI) handleEvents(w http.ResponseWriter, body []byte) {
	var pusherEvent *PusherEvent

	err := json.Unmarshal(body, &pusherEvent)

	if err != nil {
		api.log.Error("failed to parse Pusher event")
		w.WriteHeader(http.StatusUnprocessableEntity)
		return
	}

	api.broadcastEvent(pusherEvent)

	w.WriteHeader(http.StatusOK)
	w.Write([]byte("{}")) // nolint:errcheck
}

func (api *RestAPI) handleBatchEvents(w http.ResponseWriter, body []byte) {
	var payload struct {
		Batch []*PusherEvent `json:"batch"`
	}

	err := json.Unmarshal(body, &payload)

	if err != nil || payload.Batch == nil || slices.Contains(payload.Batch, nil) {
		api.log.Error("failed to parse Pusher batch events")
		w.WriteHeader(http.StatusUnprocessableEntity)
		return
	}

	for _, pusherEvent := range payload.Batch {
		api.broadcastEvent(pusherEvent)
	}

	w.WriteHeader(http.StatusOK)
	w.Write([]byte("{}")) // nolint:errcheck
}

func (api *RestAPI) broadcastEvent(pusherEvent *PusherEvent) {
	var channels []string

	if pusherEvent.Channel != "" {
		channels = append(channels, pusherEvent.Channel)
	} else {
		channels = append(channels, pusherEvent.Channels...)
	}

	api.log.Debug("event received", "event", pusherEvent.Name, "channels", channels, "info", pusherEvent.Info)

	for _, channel := range channels {
		msg := common.StreamMessage{
			Stream: channel,
			Data: string(utils.ToJSON(
				PusherBroadcast{
					Event: pusherEvent.Name,
					Data:  pusherEvent.Data,
				})),
		}

		if pusherEvent.SocketID != "" {
			msg.Meta = &common.StreamMessageMetadata{
				ExcludeSocket: pusherEvent.SocketID,
			}
		}

		api.handler.HandleBroadcast(utils.ToJSON(msg)) // nolint:errcheck
	}
}

func (api *RestAPI) handleGetUsers(w http.ResponseWriter, r *http.Request) {
	matches := channelUsersPathPattern.FindStringSubmatch(r.URL.Path)

	if len(matches) < 2 {
		api.log.Debug("invalid path for get users", "path", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
		return
	}

	channel := matches[1]

	if !strings.HasPrefix(channel, "presence-") {
		api.log.Debug("get users is only supported for presence channels", "channel", channel)
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	if !api.broker.SupportsPresence() {
		w.WriteHeader(http.StatusNotImplemented)
		return
	}

	info, err := api.broker.PresenceInfo(channel)

	if err != nil {
		api.log.Debug("failed to get presence info", "channel", channel, "error", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	users := make([]map[string]string, len(info.Records))
	for i, record := range info.Records {
		users[i] = map[string]string{"id": record.ID}
	}

	response := map[string]interface{}{"users": users}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err = jsonv2.MarshalWrite(w, response, json.DefaultOptionsV1()); err != nil {
		api.log.Error("failed to write channel users", "channel", channel, "error", err)
	}
}
