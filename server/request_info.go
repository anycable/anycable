package server

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

const (
	remoteAddrHeader = "REMOTE_ADDR"
)

type RequestInfo struct {
	RequestID string
	URL       string
	Headers   *map[string]string

	anycableHeaders map[string]string
	params          map[string]string
}

func NewRequestInfo(r *http.Request, extractor HeadersExtractor) *RequestInfo {
	var headers map[string]string

	if extractor == nil {
		headers = make(map[string]string)
	} else {
		headers = extractor.FromRequest(r)
	}

	anycableHeaders := make(map[string]string)

	// Extract headers prefixed with `X-AnyCable-` from request headers
	for k, v := range r.Header {
		if strings.HasPrefix(strings.ToLower(k), "x-anycable-") {
			anycableHeaders[strings.ToLower(k)] = v[len(v)-1]
		}
	}

	url := r.URL.String()

	if !r.URL.IsAbs() {
		// See https://github.com/golang/go/issues/28940#issuecomment-441749380
		scheme := "http://"
		if r.TLS != nil {
			scheme = "https://"
		}
		url = fmt.Sprintf("%s%s%s", scheme, r.Host, url)
	}

	params := make(map[string]string)
	urlParams := r.URL.Query()

	for k, v := range urlParams {
		params[k] = v[len(v)-1]
	}

	return &RequestInfo{RequestID: FetchRequestID(r), Headers: &headers, URL: url, params: params, anycableHeaders: anycableHeaders}
}

func (i *RequestInfo) Param(key string) string {
	if i.params == nil {
		return ""
	}

	return i.params[key]
}

func (i *RequestInfo) AnyCableHeader(key string) string {
	if i.anycableHeaders == nil {
		return ""
	}

	return i.anycableHeaders[strings.ToLower(key)]
}

// Printable ASCII identifiers (UUIDs, hex, base64, etc.) without quotes, spaces or HTML-sensitive characters
var requestIDRx = regexp.MustCompile(`\A[A-Za-z0-9._:=+/-]{1,128}\z`)

// FetchRequestID returns the `X-Request-ID` header value if it is a reasonable identifier
// and an empty string otherwise
func FetchRequestID(r *http.Request) string {
	requestID := r.Header.Get("X-Request-ID")
	if !requestIDRx.MatchString(requestID) {
		return ""
	}

	return requestID
}

func parseCookies(value string, cookieFilter []string) string {
	if len(cookieFilter) == 0 {
		return value
	}

	filter := make(map[string]bool)
	for _, cookie := range cookieFilter {
		filter[cookie] = true
	}

	result := ""
	cookies := strings.Split(value, ";")
	for _, cookie := range cookies {
		parts := strings.Split(cookie, "=")
		if len(parts) != 2 {
			continue
		}

		if filter[parts[0]] {
			result += cookie + ";"
		}
	}

	return result
}
