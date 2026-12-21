package pusher

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/anycable/anycable-go/common"
	"github.com/anycable/anycable-go/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const identifier = `{"channel":"$pusher","stream":"pucha"}`
const privateIdentifier = `{"channel":"$pusher","stream":"private-party"}`
const presenceIdentifier = `{"channel":"$pusher","stream":"presence-chat"}`

func TestPusherJSONOmissionCompatibility(t *testing.T) {
	for _, tt := range []struct {
		name string
		data any
		want string
	}{
		{"nil", nil, ""},
		{"empty string", "", `,"data":""`},
		{"empty object", map[string]any{}, `,"data":{}`},
		{"empty array", []any{}, `,"data":[]`},
		{"raw empty object", jsontext.Value(`{}`), `,"data":{}`},
		{"false", false, `,"data":false`},
		{"zero", 0, `,"data":0`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			msg := &PusherMessage{Event: "custom-event", Data: tt.data}
			want := `{"event":"custom-event"` + tt.want + `}`

			v1, err := json.Marshal(msg)
			require.NoError(t, err)
			assert.Equal(t, want, string(v1))

			v2, err := jsonv2.Marshal(msg)
			require.NoError(t, err)
			assert.Equal(t, want, string(v2))

			presence := &PusherPresenceData{UserId: "42", UserInfo: tt.data}
			want = `{"user_id":"42"` + strings.Replace(tt.want, `"data"`, `"user_info"`, 1) + `}`

			v1, err = json.Marshal(presence)
			require.NoError(t, err)
			assert.Equal(t, want, string(v1))

			v2, err = jsonv2.Marshal(presence)
			require.NoError(t, err)
			assert.Equal(t, want, string(v2))
		})
	}
}

func TestPusherEncode(t *testing.T) {
	coder := NewEncoder()

	t.Run("Reply with event and data", func(t *testing.T) {
		message := map[string]interface{}{
			"event": "custom-event",
			"data":  "custom-data",
		}
		msg := &common.Reply{Identifier: identifier, Message: message}

		expected := `{"event":"custom-event","data":"custom-data","channel":"pucha"}`

		actual, err := coder.Encode(msg)

		require.NoError(t, err)
		assert.Equal(t, expected, string(actual.Payload))
	})

	t.Run("Reply w/o event/data", func(t *testing.T) {
		msg := &common.Reply{Identifier: identifier, Message: "hello"}

		actual, err := coder.Encode(msg)

		require.NoError(t, err)
		assert.Nil(t, actual)
	})

	t.Run("Reply with private channel", func(t *testing.T) {
		message := map[string]interface{}{
			"event": "custom-event",
			"data":  "custom-data",
		}
		msg := &common.Reply{Identifier: privateIdentifier, Message: message}

		expected := `{"event":"custom-event","data":"custom-data","channel":"private-party"}`

		actual, err := coder.Encode(msg)

		require.NoError(t, err)
		assert.Equal(t, expected, string(actual.Payload))
	})

	t.Run("Ping", func(t *testing.T) {
		msg := &common.PingMessage{Type: common.PingType, Message: time.Now().Unix()}

		expected := `{"event":"pusher:ping","data":{}}`

		actual, err := coder.Encode(msg)

		require.NoError(t, err)
		assert.Equal(t, expected, string(actual.Payload))
	})

	t.Run("Pong", func(t *testing.T) {
		msg := &common.Reply{Type: common.PongType}

		expected := `{"event":"pusher:pong"}`

		actual, err := coder.Encode(msg)

		require.NoError(t, err)
		assert.Equal(t, expected, string(actual.Payload))
	})

	t.Run("Disconnect with reconnect", func(t *testing.T) {
		msg := &common.DisconnectMessage{Type: "disconnect", Reason: "server error", Reconnect: true}

		expected := `{"event":"pusher:error","data":{"message":"server error","code":4200}}`

		actual, err := coder.Encode(msg)

		require.NoError(t, err)
		assert.Equal(t, expected, string(actual.Payload))
	})

	t.Run("Disconnect without reconnect", func(t *testing.T) {
		msg := &common.DisconnectMessage{Type: "disconnect", Reason: "unauthorized", Reconnect: false}

		expected := `{"event":"pusher:error","data":{"message":"unauthorized","code":4009}}`

		actual, err := coder.Encode(msg)

		require.NoError(t, err)
		assert.Equal(t, expected, string(actual.Payload))
	})

	t.Run("Welcome", func(t *testing.T) {
		msg := &common.Reply{Type: common.WelcomeType, Sid: "lu2007"}

		expected := `{"event":"pusher:connection_established","data":"{\"socket_id\":\"lu2007\",\"activity_timeout\":30}"}`

		actual, err := coder.Encode(msg)

		require.NoError(t, err)
		assert.Equal(t, expected, string(actual.Payload))
	})

	t.Run("Confirmed", func(t *testing.T) {
		msg := &common.Reply{Type: common.ConfirmedType, Identifier: identifier}

		expected := `{"event":"pusher_internal:subscription_succeeded","data":"{}","channel":"pucha"}`

		actual, err := coder.Encode(msg)

		require.NoError(t, err)
		assert.Equal(t, expected, string(actual.Payload))
	})

	t.Run("Rejected", func(t *testing.T) {
		msg := &common.Reply{Type: common.RejectedType, Identifier: identifier}

		expected := `{"event":"pusher:error","data":{"message":"rejected","code":4009}}`

		actual, err := coder.Encode(msg)

		require.NoError(t, err)
		assert.Equal(t, expected, string(actual.Payload))
	})

	t.Run("Presence join", func(t *testing.T) {
		msg := &common.Reply{
			Type:       common.PresenceType,
			Identifier: presenceIdentifier,
			Message: map[string]interface{}{
				"type": common.PresenceJoinType,
				"id":   "42",
				"info": map[string]interface{}{"name": "Vova"},
			},
		}

		expected := `{"event":"pusher_internal:member_added","data":"{\"user_id\":\"42\",\"user_info\":{\"name\":\"Vova\"}}","channel":"presence-chat"}`

		actual, err := coder.Encode(msg)

		require.NoError(t, err)
		assert.Equal(t, expected, string(actual.Payload))
	})

	t.Run("Presence leave", func(t *testing.T) {
		msg := &common.Reply{
			Type:       common.PresenceType,
			Identifier: presenceIdentifier,
			Message: map[string]interface{}{
				"type": common.PresenceLeaveType,
				"id":   "42",
			},
		}

		expected := `{"event":"pusher_internal:member_removed","data":"{\"user_id\":\"42\"}","channel":"presence-chat"}`

		actual, err := coder.Encode(msg)

		require.NoError(t, err)
		assert.Equal(t, expected, string(actual.Payload))
	})

	t.Run("Malformed presence events", func(t *testing.T) {
		messages := map[string]interface{}{
			"empty":        map[string]interface{}{},
			"missing id":   map[string]interface{}{"type": common.PresenceJoinType},
			"numeric id":   map[string]interface{}{"type": common.PresenceJoinType, "id": json.Number("42")},
			"missing type": map[string]interface{}{"id": "42"},
			"unknown type": map[string]interface{}{"type": "update", "id": "42"},
			"numeric type": map[string]interface{}{"type": 1, "id": "42"},
			"non-map":      "join",
		}

		for name, message := range messages {
			t.Run(name, func(t *testing.T) {
				msg := &common.Reply{
					Type:       common.PresenceType,
					Identifier: presenceIdentifier,
					Message:    message,
				}

				var err error

				require.NotPanics(t, func() {
					_, err = coder.Encode(msg)
				})
				assert.Error(t, err)
			})
		}
	})
}

func TestPusherEncodeBroadcast(t *testing.T) {
	coder := NewEncoder()
	tests := []struct {
		name string
		data string
		kind string
		want string
	}{
		{"event with large number", `{"event":"custom-event","data":{"id":2675291807195071852}}`, "", `{"event":"custom-event","data":{"id":2675291807195071852},"channel":"pucha"}`},
		{"event with null data", `{"event":"custom-event","data":null}`, "", `{"event":"custom-event","channel":"pucha"}`},
		{"event without data", `{"event":"custom-event","id":2675291807195071852}`, "", `{"event":"custom-event","data":{"event":"custom-event","id":2675291807195071852},"channel":"pucha"}`},
		{"presence join", `{"type":"join","id":"42","info":{"id":2675291807195071852}}`, common.PresenceType, `{"event":"pusher_internal:member_added","data":"{\"user_id\":\"42\",\"user_info\":{\"id\":2675291807195071852}}","channel":"pucha"}`},
		{"presence leave", `{"type":"leave","id":"42"}`, common.PresenceType, `{"event":"pusher_internal:member_removed","data":"{\"user_id\":\"42\"}","channel":"pucha"}`},
		{"malformed presence", `{"type":"join","id":42}`, common.PresenceType, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reply := (&common.StreamMessage{Data: tt.data}).ToReplyFor(identifier)
			reply.Type = tt.kind
			actual, err := coder.Encode(reply)
			if tt.want == "" {
				require.Error(t, err)
				assert.Nil(t, actual)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, actual)
			assert.Equal(t, tt.want, string(actual.Payload))
		})
	}
}

func TestPusherEncodeTransmission(t *testing.T) {
	coder := NewEncoder()

	t.Run("welcome", func(t *testing.T) {
		msg := `{"type":"welcome","sid":"lu2007"}`
		expected := `{"event":"pusher:connection_established","data":"{\"socket_id\":\"lu2007\",\"activity_timeout\":30}"}`

		actual, err := coder.EncodeTransmission(msg)

		require.NoError(t, err)
		assert.Equal(t, expected, string(actual.Payload))
	})

	t.Run("confirm_subscription", func(t *testing.T) {
		msg := utils.ToJSON(common.Reply{Identifier: identifier, Type: "confirm_subscription"})
		expected := `{"event":"pusher_internal:subscription_succeeded","data":"{}","channel":"pucha"}`

		actual, err := coder.EncodeTransmission(string(msg))

		require.NoError(t, err)
		assert.Equal(t, expected, string(actual.Payload))
	})

	t.Run("confirm_subscription + presence", func(t *testing.T) {
		msg := utils.ToJSON(common.Reply{
			Identifier: identifier, Type: "confirm_subscription",
			Message: `{"presence":{"count":2,"hash":{"xyz":{"name":"jack"}}}}`,
		})
		expected := `{"event":"pusher_internal:subscription_succeeded","data":"{\"presence\":{\"count\":2,\"hash\":{\"xyz\":{\"name\":\"jack\"}}}}","channel":"pucha"}`

		actual, err := coder.EncodeTransmission(string(msg))

		require.NoError(t, err)
		assert.Equal(t, expected, string(actual.Payload))
	})

	t.Run("reject_subscription", func(t *testing.T) {
		msg := utils.ToJSON(common.Reply{Identifier: identifier, Type: "reject_subscription"})
		expected := `{"event":"pusher:error","data":{"message":"rejected","code":4009}}`

		actual, err := coder.EncodeTransmission(string(msg))

		require.NoError(t, err)
		assert.Equal(t, expected, string(actual.Payload))
	})

	t.Run("message with event", func(t *testing.T) {
		message := map[string]interface{}{
			"event": "user-joined",
			"data":  map[string]string{"name": "John"},
		}
		msg := utils.ToJSON(common.Reply{Identifier: identifier, Message: message})
		expected := `{"event":"user-joined","data":{"name":"John"},"channel":"pucha"}`

		actual, err := coder.EncodeTransmission(string(msg))

		require.NoError(t, err)
		assert.Equal(t, expected, string(actual.Payload))
	})
}

func TestPusherDecode(t *testing.T) {
	coder := NewEncoder()

	t.Run("subscribe", func(t *testing.T) {
		msg := []byte(`{"event":"pusher:subscribe","data":{"auth":"","channel":"pucha"}}`)

		actual, err := coder.Decode(msg)

		require.NoError(t, err)
		assert.Equal(t, "subscribe", actual.Command)
		assert.Equal(t, identifier, actual.Identifier)

		data, ok := actual.Data.(*PusherSubscriptionData)
		assert.True(t, ok)
		assert.Equal(t, "", data.Auth)
	})

	t.Run("subscribe to private", func(t *testing.T) {
		msg := []byte(`{"event":"pusher:subscribe","data":{"auth":"signed-private-party","channel":"private-party"}}`)

		actual, err := coder.Decode(msg)

		require.NoError(t, err)
		assert.Equal(t, "subscribe", actual.Command)
		assert.Equal(t, privateIdentifier, actual.Identifier)

		data, ok := actual.Data.(*PusherSubscriptionData)
		assert.True(t, ok)
		assert.Equal(t, "signed-private-party", data.Auth)
	})

	t.Run("unsubscribe", func(t *testing.T) {
		msg := []byte(`{"event":"pusher:unsubscribe","data":{"channel":"pucha"}}`)

		actual, err := coder.Decode(msg)

		require.NoError(t, err)
		assert.Equal(t, "unsubscribe", actual.Command)
		assert.Equal(t, identifier, actual.Identifier)
		assert.Equal(t, &PusherSubscriptionData{Channel: "pucha"}, actual.Data)
	})

	t.Run("repeated subscription data", func(t *testing.T) {
		msg := []byte(`{"EVENT":"pusher:subscribe","data":{"channel":"private-party"},"DATA":{"auth":"signed-private-party"}}`)
		actual, err := coder.Decode(msg)

		require.NoError(t, err)
		assert.Equal(t, "subscribe", actual.Command)
		assert.Equal(t, privateIdentifier, actual.Identifier)
		assert.Equal(t, &PusherSubscriptionData{Channel: "private-party", Auth: "signed-private-party"}, actual.Data)
	})

	t.Run("invalid subscription data", func(t *testing.T) {
		for _, event := range []string{SubscribeType, UnsubscribeType} {
			tests := map[string]string{
				"missing":       "",
				"null":          `,"data":null`,
				"string":        `,"data":"pucha"`,
				"array":         `,"data":[]`,
				"invalid field": `,"data":{"channel":42}`,
				"null override": `,"data":{"channel":"pucha"},"data":null`,
			}
			for name, data := range tests {
				t.Run(event+"/"+name, func(t *testing.T) {
					msg := []byte(fmt.Sprintf(`{"event":%q%s}`, event, data))
					actual, err := coder.Decode(msg)

					require.Error(t, err)
					assert.Nil(t, actual)
				})
			}
		}
	})

	t.Run("ping", func(t *testing.T) {
		msg := []byte(`{"event":"pusher:ping","data":{}}`)

		actual, err := coder.Decode(msg)

		require.NoError(t, err)
		assert.Equal(t, "ping", actual.Command)
	})

	t.Run("pong", func(t *testing.T) {
		msg := []byte(`{"event":"pusher:pong"}`)

		actual, err := coder.Decode(msg)

		require.NoError(t, err)
		assert.Equal(t, "pong", actual.Command)
	})

	t.Run("client event", func(t *testing.T) {
		msg := []byte(`{"event":"client-message","data":{"text":"hello","count":42},"channel":"private-party"}`)
		actual, err := coder.Decode(msg)

		payload := &PusherClientEvent{
			Event:   "client-message",
			Channel: "private-party",
			Data: map[string]interface{}{
				"text":  "hello",
				"count": float64(42),
			},
		}

		assert.NoError(t, err)
		require.NotNil(t, actual)
		assert.Equal(t, "whisper", actual.Command)
		assert.Equal(t, privateIdentifier, actual.Identifier)
		assert.Equal(t, payload, actual.Data)
	})

	t.Run("client event payload types", func(t *testing.T) {
		tests := []struct {
			data string
			want any
		}{
			{"", nil},
			{`,"data":null`, nil},
			{`,"data":"hello"`, "hello"},
			{`,"data":[1,true]`, []any{float64(1), true}},
		}
		for _, tt := range tests {
			msg := []byte(fmt.Sprintf(`{"event":"client-message","channel":"private-party"%s}`, tt.data))
			actual, err := coder.Decode(msg)

			require.NoError(t, err)
			assert.Equal(t, "whisper", actual.Command)
			assert.Equal(t, privateIdentifier, actual.Identifier)
			assert.Equal(t, &PusherClientEvent{Event: "client-message", Channel: "private-party", Data: tt.want}, actual.Data)
		}
	})

	t.Run("malformed event", func(t *testing.T) {
		for _, msg := range []string{`null`, `{"event":"pusher:ping","data":{`, `{"event":"pusher:pong"} {}`} {
			actual, err := coder.Decode([]byte(msg))
			require.Error(t, err)
			assert.Nil(t, actual)
		}
	})

	t.Run("custom event", func(t *testing.T) {
		msg := []byte(`{"event":"custom-message","data":{"channel":"test-channel","text":"hello"}}`)

		actual, err := coder.Decode(msg)

		assert.Error(t, err)
		assert.Nil(t, actual)
	})
}
