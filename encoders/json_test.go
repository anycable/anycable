package encoders

import (
	"encoding/json"
	"encoding/json/jsontext"
	"testing"

	"github.com/anycable/anycable-go/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJSONEncoder(t *testing.T) {
	coder := JSON{}

	t.Run(".Encode", func(t *testing.T) {
		msg := &common.Reply{Type: "test", Identifier: "test_channel", Message: "hello"}

		expected := []byte("{\"type\":\"test\",\"identifier\":\"test_channel\",\"message\":\"hello\"}")

		actual, err := coder.Encode(msg)

		assert.NoError(t, err)
		assert.Equal(t, expected, actual.Payload)
	})

	t.Run(".EncodeTransmission", func(t *testing.T) {
		msg := "{\"type\":\"test\",\"identifier\":\"test_channel\",\"message\":\"hello\"}"
		expected := []byte(msg)

		actual, err := coder.EncodeTransmission(msg)

		assert.NoError(t, err)
		assert.Equal(t, expected, actual.Payload)
	})

	t.Run(".Decode", func(t *testing.T) {
		msg := []byte("{\"command\":\"test\",\"identifier\":\"test_channel\",\"data\":\"hello\"}")

		actual, err := coder.Decode(msg)

		assert.NoError(t, err)
		assert.Equal(t, actual.Command, "test")
		assert.Equal(t, actual.Identifier, "test_channel")
		assert.Equal(t, actual.Data, "hello")
	})
}

func TestJSONEncoderWireCompatibility(t *testing.T) {
	tests := []struct {
		name    string
		payload any
		want    string
	}{
		{"nil map", map[string]any(nil), `null`},
		{"nil slice", []any(nil), `null`},
		{"map order and escaping", map[string]string{"z": "<tag>", "a": "first"}, `{"a":"first","z":"\u003ctag\u003e"}`},
		{"invalid UTF-8", "\xff", "\"\uFFFD\""},
		{"raw duplicate names", jsontext.Value(`{"x":1,"x":2}`), `{"x":1,"x":2}`},
		{"application struct", struct {
			False bool   `json:"false,omitempty"`
			Zero  int    `json:"zero,omitempty"`
			Empty any    `json:"empty,omitempty"`
			ID    string `json:"id"`
		}{Empty: []any{}, ID: "42"}, `{"empty":[],"id":"42"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg := &common.Reply{Identifier: "channel", Message: tt.payload}
			want := `{"identifier":"channel","message":` + tt.want + `}`
			legacy, err := json.Marshal(msg)
			require.NoError(t, err)
			assert.Equal(t, want, string(legacy))

			frame, err := (JSON{}).Encode(msg)
			require.NoError(t, err)
			assert.Equal(t, want, string(frame.Payload))
		})
	}
}
