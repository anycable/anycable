package common

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"testing"

	"github.com/anycable/anycable-go/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnvMergeConnectionState(t *testing.T) {
	env := NewSessionEnv("", nil)
	(*env.ConnectionState)["a"] = "old"

	t.Run("when adding and rewriting", func(t *testing.T) {
		env.MergeConnectionState(&map[string]string{"a": "new", "b": "super new"})

		assert.Len(t, *env.ConnectionState, 2)
		assert.Equal(t, "new", (*env.ConnectionState)["a"])
		assert.Equal(t, "super new", (*env.ConnectionState)["b"])
	})
}

func TestEnvMergeChannelState(t *testing.T) {
	env := NewSessionEnv("", nil)
	(*env.ChannelStates)["id"] = map[string]string{"a": "old"}

	t.Run("when adding and rewriting", func(t *testing.T) {
		env.MergeChannelState("id", &map[string]string{"a": "new", "b": "super new"})

		assert.Len(t, (*env.ChannelStates)["id"], 2)
		assert.Equal(t, "new", (*env.ChannelStates)["id"]["a"])
		assert.Equal(t, "super new", (*env.ChannelStates)["id"]["b"])
	})

	t.Run("when new channel", func(t *testing.T) {
		env.MergeChannelState("id2", &map[string]string{"a": "new"})

		assert.Len(t, (*env.ChannelStates)["id2"], 1)
		assert.Equal(t, "new", (*env.ChannelStates)["id2"]["a"])
	})
}

func TestEnvGetChannelStateField(t *testing.T) {
	env := NewSessionEnv("", nil)
	(*env.ChannelStates)["id"] = map[string]string{"a": "old"}

	assert.Equal(t, "old", env.GetChannelStateField("id", "a"))
	assert.Equal(t, "", env.GetChannelStateField("no_id", "a"))
	assert.Equal(t, "", env.GetChannelStateField("id", "no_field"))
}

func TestEnvGetConnectionStateField(t *testing.T) {
	env := NewSessionEnv("", nil)
	(*env.ConnectionState)["a"] = "old"

	assert.Equal(t, "old", env.GetConnectionStateField("a"))
	assert.Equal(t, "", env.GetConnectionStateField("no_a"))
}

func TestPubSubMessageFromJSON(t *testing.T) {
	t.Run("Remote disconnect message", func(t *testing.T) {
		msg := []byte("{\"command\":\"disconnect\",\"payload\":{\"identifier\":\"14\",\"reconnect\":false}}")

		result, err := PubSubMessageFromJSON(msg)
		assert.Nil(t, err)

		casted := result.(RemoteCommandMessage)

		assert.Equal(t, "disconnect", casted.Command)

		dmsg, _ := casted.ToRemoteDisconnectMessage()

		assert.Equal(t, "14", dmsg.Identifier)
		assert.Equal(t, false, dmsg.Reconnect)
	})

	t.Run("Broadcast message", func(t *testing.T) {
		msg := []byte("{\"stream\":\"bread-test\",\"data\":\"test\"}")

		result, err := PubSubMessageFromJSON(msg)
		assert.Nil(t, err)

		casted := result.(StreamMessage)
		assert.Equal(t, "bread-test", casted.Stream)
		assert.Equal(t, "test", casted.Data)
	})

	t.Run("Batch broadcast message", func(t *testing.T) {
		msg := []byte(`[{"stream":"bread-test","data":"test"}]`)

		result, err := PubSubMessageFromJSON(msg)
		assert.Nil(t, err)

		casted, ok := result.([]StreamMessage)
		if assert.True(t, ok) && assert.Len(t, casted, 1) {
			assert.Equal(t, "bread-test", casted[0].Stream)
			assert.Equal(t, "test", casted[0].Data)
		}

		msg2 := []byte(`[{"stream":"bread-test","data":"test"},{"stream":"bread-test-2","data":"test-2"}]`)

		result2, err := PubSubMessageFromJSON(msg2)
		assert.Nil(t, err)

		casted2, ok := result2.([]StreamMessage)
		if assert.True(t, ok) && assert.Len(t, casted2, 2) {
			assert.Equal(t, "bread-test", casted2[0].Stream)
			assert.Equal(t, "test", casted2[0].Data)
			assert.Equal(t, "bread-test-2", casted2[1].Stream)
			assert.Equal(t, "test-2", casted2[1].Data)
		}
	})

	t.Run("Null in the middle of a batch", func(t *testing.T) {
		result, err := PubSubMessageFromJSON([]byte(` [{"stream":"one"},null,{"stream":"two"}]`))
		assert.Nil(t, result)
		var semanticErr *jsonv2.SemanticError
		if assert.ErrorAs(t, err, &semanticErr) {
			assert.Equal(t, jsontext.KindNull, semanticErr.JSONKind)
			assert.Equal(t, jsontext.Pointer("/1"), semanticErr.JSONPointer)
		}
	})

	invalidBatches := []struct {
		name string
		raw  []byte
	}{
		{"null only", []byte(`[null]`)},
		{"leading null", []byte(`[null,{"stream":"bread-test"}]`)},
		{"trailing null", []byte(`[{"stream":"bread-test","data":"test"},null]`)},
		{"empty array", []byte(`[]`)},
	}

	for _, tc := range invalidBatches {
		t.Run("Invalid batch/"+tc.name, func(t *testing.T) {
			result, err := PubSubMessageFromJSON(tc.raw)
			assert.Errorf(t, err, "got batch %v", result)
			assert.Nil(t, result)
		})
	}
}

func TestConfirmationMessage(t *testing.T) {
	assert.Equal(t, "{\"type\":\"confirm_subscription\",\"identifier\":\"test_channel\"}", ConfirmationMessage("test_channel"))
}

func TestRejectionMessage(t *testing.T) {
	assert.Equal(t, "{\"type\":\"reject_subscription\",\"identifier\":\"test_channel\"}", RejectionMessage("test_channel"))
}

func TestStreamMessageToReplyFor(t *testing.T) {
	t.Run("preserves large integers precision", func(t *testing.T) {
		sm := StreamMessage{Stream: "s", Data: `{"sender_id":2675291807195071852,"name":"test"}`}

		reply := sm.ToReplyFor("test_channel")

		assert.JSONEq(t, `{"sender_id":2675291807195071852,"name":"test"}`, string(utils.ToJSON(reply.Message)))
		// JSONEq decodes both sides into float64, so it can't tell a rounded id apart: check the digits too
		assert.Contains(t, string(utils.ToJSON(reply.Message)), `"sender_id":2675291807195071852`)
	})

	t.Run("keeps objects and arrays as raw JSON", func(t *testing.T) {
		for _, data := range []string{
			` { "z": 1, "a": {"id":2675291807195071852,"text":"\u0061"} } `,
			`[1e1000, {"id":2675291807195071852}, -0]`,
			`{}`,
			`[]`,
		} {
			reply := (&StreamMessage{Data: data}).ToReplyFor("test_channel")
			assert.Equal(t, jsontext.Value(data), reply.Message)
		}
	})

	t.Run("preserves raw wire representation and escaping", func(t *testing.T) {
		sm := StreamMessage{Data: ` { "z": 1, "a": "\u0061<&>" } `}
		reply := sm.ToReplyFor("test_channel")
		assert.Equal(t, `{"identifier":"test_channel","message":{"z":1,"a":"\u0061\u003c\u0026\u003e"}}`, string(utils.ToJSON(reply)))
	})

	t.Run("decoding raw data preserves nested number precision", func(t *testing.T) {
		sm := StreamMessage{Data: `{"numbers":[2675291807195071852,1e1000,{"n":-0.1234567890123456789}]}`}
		reply := sm.ToReplyFor("test_channel")
		decoded, err := reply.DecodedMessage()
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"numbers": []any{
			json.Number("2675291807195071852"), json.Number("1e1000"), map[string]any{"n": json.Number("-0.1234567890123456789")},
		}}, decoded)
		assert.Equal(t, jsontext.Value(sm.Data), reply.Message)
	})

	t.Run("legacy duplicate key handling", func(t *testing.T) {
		sm := StreamMessage{Data: `{"x":{"a":1},"x":{"b":2675291807195071852},"y":{"a":1,"\u0061":2}}`}
		reply := sm.ToReplyFor("test_channel")
		assert.Equal(t, map[string]any{
			"x": map[string]any{"b": json.Number("2675291807195071852")},
			"y": map[string]any{"a": json.Number("2")},
		}, reply.Message)
		assert.Equal(t, `{"identifier":"test_channel","message":{"x":{"b":2675291807195071852},"y":{"a":2}}}`, string(utils.ToJSON(reply)))
	})

	t.Run("legacy invalid UTF-8 handling", func(t *testing.T) {
		for _, data := range []string{"{\"s\":\"\xff\"}", `{"s":"\ud800"}`} {
			reply := (&StreamMessage{Data: data}).ToReplyFor("test_channel")
			assert.Equal(t, map[string]any{"s": "\uFFFD"}, reply.Message)
		}
	})

	t.Run("scalars and invalid data", func(t *testing.T) {
		for _, tc := range []struct {
			data string
			want any
		}{
			{`"a\nb"`, "a\nb"},
			{`""`, ""},
			{`false`, false},
			{`1e1000`, json.Number("1e1000")},
			{`null`, "null"},
			{` null `, " null "},
			{``, ""},
			{`plain string`, "plain string"},
			{`{"x":1`, `{"x":1`},
			{`[1] [2]`, `[1] [2]`},
			{`{"x":1} trailing`, `{"x":1} trailing`},
		} {
			reply := (&StreamMessage{Data: tc.data}).ToReplyFor("test_channel")
			assert.Equal(t, tc.want, reply.Message, "input %q", tc.data)
		}
	})

	t.Run("with trailing garbage", func(t *testing.T) {
		sm := StreamMessage{Stream: "s", Data: "123abc"}

		reply := sm.ToReplyFor("test_channel")

		assert.Equal(t, "123abc", reply.Message)
	})
}

func TestMessageJSONSerialization(t *testing.T) {
	command := `{
		"command": "subscribe",
		"identifier": "test_channel",
		"data": {"foo": "bar"},
		"history": {
			"since": 20202020,
			"streams": {
				"1": {
					"epoch": "test",
					"offset": 14
				},
				"2": {
					"epoch": "test",
					"offset": 42
				}
			}
		}
	}`

	var msg Message

	err := json.Unmarshal([]byte(command), &msg)
	assert.NoError(t, err)

	assert.Equal(t, msg.Command, "subscribe")
	assert.Equal(t, msg.Identifier, "test_channel")
	assert.Equal(t, msg.Data.(map[string]interface{}), map[string]interface{}{"foo": "bar"})
	assert.EqualValues(t, msg.History.Since, 20202020)
	assert.Equal(t, msg.History.Streams["1"], HistoryPosition{Epoch: "test", Offset: 14})
	assert.Equal(t, msg.History.Streams["2"], HistoryPosition{Epoch: "test", Offset: 42})
}

func TestMessageJSONOmissionCompatibility(t *testing.T) {
	tests := []struct {
		name string
		msg  any
		want string
	}{
		{"reply without payload", &Reply{Identifier: "channel"}, `{"identifier":"channel"}`},
		{"reply with empty string", &Reply{Identifier: "channel", Message: ""}, `{"identifier":"channel","message":""}`},
		{"reply with empty object", &Reply{Identifier: "channel", Message: map[string]any{}}, `{"identifier":"channel","message":{}}`},
		{"reply with empty array", &Reply{Identifier: "channel", Message: []any{}}, `{"identifier":"channel","message":[]}`},
		{"reply with raw empty object", &Reply{Identifier: "channel", Message: jsontext.Value(`{}`)}, `{"identifier":"channel","message":{}}`},
		{"reply with raw empty array", &Reply{Identifier: "channel", Message: jsontext.Value(`[]`)}, `{"identifier":"channel","message":[]}`},
		{"reply with false payload", &Reply{Identifier: "channel", Message: false}, `{"identifier":"channel","message":false}`},
		{"reply with zero payload", &Reply{Identifier: "channel", Message: 0}, `{"identifier":"channel","message":0}`},
		{"reply with nil pointer payload", &Reply{Identifier: "channel", Message: (*string)(nil)}, `{"identifier":"channel","message":null}`},
		{"reply with restoration fields", &Reply{Reconnect: true, Offset: 42, Restored: true, RestoredIDs: []string{"id"}}, `{"reconnect":true,"offset":42,"restored":true,"restored_ids":["id"]}`},
		{"reply with empty restored IDs", &Reply{RestoredIDs: []string{}}, `{}`},
		{"reply with presence", &Reply{Presence: &PresenceEvent{ID: "42", Info: map[string]any{}}}, `{"presence":{"info":{},"id":"42"}}`},
		{"ping without payload", &PingMessage{Type: PingType}, `{"type":"ping"}`},
		{"ping with empty payload", &PingMessage{Type: PingType, Message: ""}, `{"type":"ping","message":""}`},
		{"disconnect without reconnect", NewDisconnectMessage("unauthorized", false), `{"type":"disconnect","reason":"unauthorized","reconnect":false}`},
		{"stream without metadata", &StreamMessage{Stream: "s", Data: "{}"}, `{"stream":"s","data":"{}"}`},
		{"stream with empty metadata", &StreamMessage{Stream: "s", Data: "{}", Meta: &StreamMessageMetadata{}}, `{"stream":"s","data":"{}","meta":{}}`},
		{"stream with metadata and offset", &StreamMessage{Stream: "s", Data: "{}", Meta: &StreamMessageMetadata{Transient: true}, Offset: 42, Epoch: "test"}, `{"stream":"s","data":"{}","meta":{"transient":true},"offset":42,"epoch":"test"}`},
		{"presence with internal metadata", &PresenceEvent{ID: "42", Meta: &StreamMessageMetadata{ExcludeSocket: "1.2"}}, `{"id":"42"}`},
		{"presence without records", &PresenceInfo{Records: []*PresenceEvent{}}, `{"total":0}`},
		{"history with streams", &HistoryRequest{Streams: map[string]HistoryPosition{"s": {}}}, `{"streams":{"s":{"epoch":"","offset":0}}}`},
		{"command without history", &Message{Command: "subscribe", Identifier: "channel"}, `{"command":"subscribe","identifier":"channel"}`},
		{"command with empty data", &Message{Command: "subscribe", Data: "", History: HistoryRequest{Since: 42}}, `{"command":"subscribe","identifier":"","data":"","history":{"since":42}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v1, err := json.Marshal(tt.msg)
			require.NoError(t, err)
			assert.Equal(t, tt.want, string(v1))

			v2, err := jsonv2.Marshal(tt.msg)
			require.NoError(t, err)
			assert.Equal(t, tt.want, string(v2))
		})
	}
}
