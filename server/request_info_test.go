package server

import (
	"crypto/tls"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFetchRequestID(t *testing.T) {
	t.Run("Without request id", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/", nil)

		assert.Equal(t, "", FetchRequestID(req))
	})

	t.Run("With request id", func(t *testing.T) {
		for _, val := range []string{"external-request-id", "1700000000.424242", "f058ebd6-02f7-4d3f-942e-904344e8cde5", "Zm9vYmFy/+=", "a:b_c"} {
			req := httptest.NewRequest("GET", "/", nil)
			req.Header.Set("x-request-id", val)

			assert.Equal(t, val, FetchRequestID(req))
		}
	})

	t.Run("With invalid request id", func(t *testing.T) {
		for _, val := range []string{strings.Repeat("a", 129), "with space", "new\tline", "юникод", `a","user_id":"1`, "<script>", "a\\b", "a'b"} {
			req := httptest.NewRequest("GET", "/", nil)
			req.Header.Set("x-request-id", val)

			assert.Equal(t, "", FetchRequestID(req))
		}
	})
}

func TestRequestInfo(t *testing.T) {
	t.Run("With just path", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/cable", nil)
		info := NewRequestInfo(req, nil)
		assert.Equal(t, "http://example.com/cable", info.URL)
	})

	t.Run("With just path + TLS", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/cable", nil)
		req.TLS = &tls.ConnectionState{}
		info := NewRequestInfo(req, nil)
		assert.Equal(t, "https://example.com/cable", info.URL)
	})

	t.Run("With fully qualified URL", func(t *testing.T) {
		req := httptest.NewRequest("GET", "ws://anycable.io/cable", nil)
		info := NewRequestInfo(req, nil)
		assert.Equal(t, "ws://anycable.io/cable", info.URL)
	})

	t.Run("With params", func(t *testing.T) {
		req := httptest.NewRequest("GET", "ws://anycable.io/cable?pi=3&pp=no&pi=5", nil)
		info := NewRequestInfo(req, nil)
		assert.Equal(t, "5", info.Param("pi"))
		assert.Equal(t, "no", info.Param("pp"))

		blank_info := RequestInfo{}
		assert.Equal(t, "", blank_info.Param("pi"))
	})

	t.Run("With AnyCable Headers", func(t *testing.T) {
		req := httptest.NewRequest("GET", "ws://anycable.io/cable?pi=3&pp=no&pi=5", nil)
		req.Header.Set("x-anycable-sid", "432")
		req.Header.Set("X-AnyCable-Ping-Interval", "10")
		info := NewRequestInfo(req, nil)
		assert.Equal(t, "432", info.AnyCableHeader("X-ANYCABLE-SID"))
		assert.Equal(t, "10", info.AnyCableHeader("x-anycable-ping-interval"))

		blank_info := RequestInfo{}
		assert.Equal(t, "", blank_info.AnyCableHeader("SID"))
	})
}
