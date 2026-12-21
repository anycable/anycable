package encoders

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"testing"

	"github.com/anycable/anycable-go/common"
	"github.com/anycable/anycable-go/ws"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type MockMessage struct {
	Encoded int
	Value   string
}

func (m *MockMessage) GetType() string {
	return "mock"
}

func TestEncodingCache(t *testing.T) {
	msg := &MockMessage{Value: "mock"}

	c := NewEncodingCache()

	callback := func(msg EncodedMessage) (*ws.SentFrame, error) {
		if m, ok := msg.(*MockMessage); ok {
			m.Encoded++
			return &ws.SentFrame{FrameType: ws.TextFrame, Payload: []byte(m.Value)}, nil
		}
		return nil, nil
	}

	v, _ := c.Fetch(msg, "mock", callback)
	assert.Equal(t, []byte("mock"), v.Payload)

	v, _ = c.Fetch(msg, "mock", callback)
	assert.Equal(t, []byte("mock"), v.Payload)
	assert.Equal(t, 1, msg.Encoded)
}

func TestCachedEncodedMessageMarshalJSON(t *testing.T) {
	for _, payload := range []any{
		nil,
		"",
		map[string]any{},
		[]any{},
		map[string]any(nil),
		[]any(nil),
		"\xff",
		map[string]any{"z": "<tag>", "a": json.Number("2675291807195071852")},
		jsontext.Value(` { "z": 2675291807195071852, "a": "\u0061<&>" } `),
		jsontext.Value(`{"dup":1,"dup":2}`),
	} {
		msg := &common.Reply{Identifier: "channel", Message: payload}
		cached := NewCachedEncodedMessage(msg)

		want, err := json.Marshal(msg)
		require.NoError(t, err)
		actual, err := json.Marshal(cached)
		require.NoError(t, err)
		assert.Equal(t, want, actual)

		actual, err = cached.MarshalJSON()
		require.NoError(t, err)
		assert.Equal(t, want, actual)

		coder := JSON{}
		frame, err := coder.Encode(cached)
		require.NoError(t, err)
		assert.Equal(t, want, frame.Payload)
	}
}

func TestCachedEncodedMessageMarshalJSONTo(t *testing.T) {
	msg := &common.Reply{Identifier: "<channel>", Offset: 42, Message: map[string]any{"z": "<tag>", "a": 123}}
	cached := NewCachedEncodedMessage(msg)
	opts := []jsonv2.Options{
		jsonv2.Deterministic(true),
		jsonv2.StringifyNumbers(true),
		jsontext.Multiline(true),
	}

	want, err := jsonv2.Marshal([]EncodedMessage{msg, msg}, opts...)
	require.NoError(t, err)
	actual, err := jsonv2.Marshal([]EncodedMessage{cached, msg}, opts...)
	require.NoError(t, err)
	assert.Equal(t, want, actual)
}
